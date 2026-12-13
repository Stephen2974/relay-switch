package remote

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Tunnels maintains at most one reverse forward per server ID. The listener
// and its fixed destination are both IPv4 loopback addresses.
type Tunnels struct {
	mu       sync.Mutex
	target   string
	sessions map[string]*tunnel
}

type tunnel struct {
	server   Server
	state    string
	cancel   context.CancelFunc
	ready    chan struct{}
	startErr error
	done     chan struct{}
}

func NewTunnels(localPort int) *Tunnels {
	return &Tunnels{
		target:   net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)),
		sessions: make(map[string]*tunnel),
	}
}

func (m *Tunnels) Status(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.sessions[id]; t != nil {
		return t.state
	}
	return "off"
}

// Start waits for initial SSH authentication and successful remote binding.
// Canceling the request later must not tear down an established tunnel.
func (m *Tunnels) Start(ctx context.Context, s Server) error {
	if err := contextErr(ctx); err != nil {
		return err
	}
	if s.TunnelPort < 1024 || s.TunnelPort > 65535 {
		return errors.New("反向隧道端口必须在 1024 和 65535 之间。")
	}
	m.mu.Lock()
	old := m.sessions[s.ID]
	if old != nil && old.server == s {
		switch old.state {
		case "online":
			m.mu.Unlock()
			return nil
		case "connecting":
			m.mu.Unlock()
			select {
			case <-old.ready:
				return old.startErr
			case <-ctx.Done():
				return contextErr(ctx)
			}
		}
	}
	lifetime, cancel := context.WithCancel(context.Background())
	t := &tunnel{server: s, state: "connecting", cancel: cancel,
		ready: make(chan struct{}), done: make(chan struct{})}
	m.sessions[s.ID] = t
	if old != nil {
		old.cancel()
	}
	m.mu.Unlock()
	go m.run(lifetime, t, old)
	select {
	case <-t.ready:
		return t.startErr
	case <-ctx.Done():
		m.mu.Lock()
		if m.sessions[s.ID] == t {
			delete(m.sessions, s.ID)
		}
		m.mu.Unlock()
		cancel()
		<-t.done
		return contextErr(ctx)
	}
}

func (m *Tunnels) Stop(id string) {
	m.mu.Lock()
	t := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if t != nil {
		t.cancel()
		<-t.done
	}
}

// Close is reusable so the vault can be unlocked again in the same process.
func (m *Tunnels) Close() {
	m.mu.Lock()
	all := m.sessions
	m.sessions = make(map[string]*tunnel)
	m.mu.Unlock()
	for _, t := range all {
		t.cancel()
	}
	for _, t := range all {
		<-t.done
	}
}

func (m *Tunnels) run(ctx context.Context, t, old *tunnel) {
	defer close(t.done)
	defer t.cancel()
	if old != nil {
		<-old.done
	}
	first := true
	setState := func(state string, err error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		t.state = state
		if state == "error" {
			t.server = Server{}
		}
		if first {
			first = false
			t.startErr = err
			close(t.ready)
		}
	}
	delay := time.Second
	for {
		client, listener, err := openForward(ctx, t.server)
		if err != nil {
			var auth authError
			if first || errors.As(err, &auth) {
				setState("error", err)
				return
			}
		} else {
			setState("online", nil)
			delay = time.Second
			acceptForward(ctx, client, listener, m.target)
		}
		setState("retrying", nil)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = min(delay*2, 30*time.Second)
		}
	}
}

func openForward(ctx context.Context, s Server) (*ssh.Client, net.Listener, error) {
	client, err := connect(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { client.Close() })
	address := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: s.TunnelPort}
	listener, err := client.ListenTCP(address)
	if !stop() || contextErr(ctx) != nil || err != nil {
		client.Close()
		if cause := contextErr(ctx); cause != nil {
			return nil, nil, cause
		}
		return nil, nil, errors.New("无法开启反向隧道，请检查远端端口是否占用及 SSH 转发权限。")
	}
	return client, listener, nil
}

func keepalive(ctx context.Context, client *ssh.Client) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			// Even a negative reply proves the peer is reachable.
			deadline := time.AfterFunc(45*time.Second, func() { client.Close() })
			_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
			deadline.Stop()
			if err != nil {
				client.Close()
				return
			}
		}
	}
}

func acceptForward(ctx context.Context, client *ssh.Client, listener net.Listener, target string) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { client.Close() })
	var workers sync.WaitGroup
	workers.Go(func() { keepalive(ctx, client) })
	defer func() {
		cancel()
		stop()
		client.Close()
		listener.Close()
		workers.Wait()
	}()
	slots := make(chan struct{}, 128)
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		// GatewayPorts can override a bind address. Also validate the client
		// IP reported for every forwarded connection.
		if addr, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !addr.IP.IsLoopback() {
			conn.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
			workers.Go(func() {
				defer func() { <-slots }()
				bridge(ctx, conn, target)
			})
		default:
			conn.Close()
		}
	}
}

func bridge(ctx context.Context, incoming net.Conn, target string) {
	defer incoming.Close()
	local, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", target)
	if err != nil {
		return
	}
	defer local.Close()
	stop := context.AfterFunc(ctx, func() { local.Close() })
	defer stop()
	pipe := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		// Permit half-close for requests whose response follows request EOF.
		if half, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			half.CloseWrite()
		} else {
			dst.Close()
			src.Close()
		}
	}
	var sides sync.WaitGroup
	sides.Go(func() { pipe(local, incoming) })
	pipe(incoming, local)
	sides.Wait()
}
