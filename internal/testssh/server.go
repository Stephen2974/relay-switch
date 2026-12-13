// Package testssh supplies a disposable loopback-only SSH server to integration
// tests. No shell, command execution, direct forwarding or real keys are used.
package testssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Stephen2974/relay-switch/internal/remote"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type Options struct {
	PublicKey       ssh.PublicKey
	DenyForward     bool
	DenySFTP        bool
	FailRename      string // home-relative destination
	Symlink         string // simulate symlink attributes on Windows too
	DenyPrivateMode bool
}

type Fixture struct {
	Server        remote.Server
	Home          string
	PasswordCalls atomic.Int32
	PauseSFTP     atomic.Bool
	Forwards      atomic.Int32
	options       Options
	root          *os.Root
	modes         sync.Map
	listener      net.Listener
	workers       sync.WaitGroup
	peers         sync.Map
	closed        atomic.Bool
}

// New creates a temporary home and registers cleanup with the test.
func New(t testing.TB, options ...Options) *Fixture {
	t.Helper()
	var opts Options
	if len(options) > 0 {
		opts = options[0]
	}
	f, err := Listen(t.TempDir(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

// Listen starts an isolated fixture in an existing, disposable directory.
// Call Close when done. Credentials and host keys are freshly generated.
func Listen(home string, options Options) (*Fixture, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		root.Close()
		return nil, err
	}
	reserved, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		root.Close()
		l.Close()
		return nil, err
	}
	defer reserved.Close()
	target := remote.Server{
		ID: "integration-server", Name: "Integration SSH", Host: "127.0.0.1",
		Username: "tester", Auth: "password", Password: rand.Text(),
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
		Port:        l.Addr().(*net.TCPAddr).Port, TunnelPort: reserved.Addr().(*net.TCPAddr).Port,
	}
	f := &Fixture{Server: target, Home: home, root: root, listener: l, options: options}
	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			f.PasswordCalls.Add(1)
			if c.User() == target.Username && string(password) == target.Password {
				return nil, nil
			}
			return nil, errors.New("wrong test password")
		},
	}
	if options.PublicKey != nil {
		config.PublicKeyCallback = func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() == target.Username && ssh.FingerprintSHA256(key) == ssh.FingerprintSHA256(options.PublicKey) {
				return nil, nil
			}
			return nil, errors.New("wrong test key")
		}
	}
	config.AddHostKey(signer)
	f.workers.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			f.peers.Store(conn, true)
			if f.closed.Load() {
				conn.Close()
				f.peers.Delete(conn)
				return
			}
			f.workers.Go(func() {
				defer f.peers.Delete(conn)
				defer conn.Close()
				f.serve(conn, config)
			})
		}
	})
	return f, nil
}

func (f *Fixture) Disconnect() {
	f.peers.Range(func(conn, _ any) bool {
		conn.(net.Conn).Close()
		return true
	})
}

func (f *Fixture) Close() {
	if f.closed.Swap(true) {
		return
	}
	f.listener.Close()
	f.Disconnect()
	f.workers.Wait()
	f.root.Close()
}

func (f *Fixture) serve(conn net.Conn, config *ssh.ServerConfig) {
	client, opens, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	var sessions sync.WaitGroup
	sessions.Go(func() { f.requests(client, requests) })
	for pending := range opens {
		if pending.ChannelType() != "session" {
			pending.Reject(ssh.Prohibited, "SFTP only")
			continue
		}
		sessions.Go(func() {
			channel, reqs, err := pending.Accept()
			if err != nil {
				return
			}
			defer channel.Close()
			req := <-reqs
			var subsystem struct{ Name string }
			if req == nil {
				return
			}
			if f.options.DenySFTP || req.Type != "subsystem" || ssh.Unmarshal(req.Payload, &subsystem) != nil || subsystem.Name != "sftp" {
				req.Reply(false, nil)
				return
			}
			if f.PauseSFTP.Load() {
				ssh.DiscardRequests(reqs)
				return
			}
			req.Reply(true, nil)
			go ssh.DiscardRequests(reqs)
			server := sftp.NewRequestServer(channel, sftp.Handlers{
				FileGet: f, FilePut: f, FileCmd: f, FileList: f,
			})
			defer server.Close()
			server.Serve()
		})
	}
	client.Close()
	sessions.Wait()
}

type bindRequest struct {
	Host string
	Port uint32
}

func (f *Fixture) requests(client *ssh.ServerConn, requests <-chan *ssh.Request) {
	var l net.Listener
	var workers sync.WaitGroup
	for req := range requests {
		if req.Type == "keepalive@openssh.com" {
			req.Reply(true, nil)
			continue
		}
		if req.Type == "cancel-tcpip-forward" && l != nil {
			l.Close()
			l = nil
			req.Reply(true, nil)
			continue
		}
		var b bindRequest
		if f.options.DenyForward || l != nil || req.Type != "tcpip-forward" ||
			ssh.Unmarshal(req.Payload, &b) != nil || b.Host != "127.0.0.1" || b.Port < 1024 || b.Port > 65535 {
			req.Reply(false, nil)
			continue
		}
		addr := &net.TCPAddr{IP: net.ParseIP(b.Host), Port: int(b.Port)}
		listener, err := net.ListenTCP("tcp4", addr)
		if err != nil {
			req.Reply(false, nil)
			continue
		}
		l = listener
		f.Forwards.Add(1)
		req.Reply(true, nil)
		workers.Go(func() {
			for {
				conn, err := listener.AcceptTCP()
				if err != nil {
					return
				}
				workers.Go(func() { forward(client, b, conn) })
			}
		})
	}
	if l != nil {
		l.Close()
	}
	workers.Wait()
}

func forward(client *ssh.ServerConn, bind bindRequest, conn *net.TCPConn) {
	defer conn.Close()
	origin := conn.RemoteAddr().(*net.TCPAddr)
	data := struct {
		Host       string
		Port       uint32
		Source     string
		SourcePort uint32
	}{bind.Host, bind.Port, origin.IP.String(), uint32(origin.Port)}
	ch, reqs, err := client.OpenChannel("forwarded-tcpip", ssh.Marshal(data))
	if err != nil {
		return
	}
	defer ch.Close()
	go ssh.DiscardRequests(reqs)
	go func() {
		io.Copy(ch, conn)
		ch.CloseWrite()
	}()
	io.Copy(conn, ch)
}
