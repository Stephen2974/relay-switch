package remote

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

var errOffline = errors.New("SSH 会话已断开，请重新连接服务器。")

// Session owns one authenticated SSH transport. It holds no credentials for
// redialing. A disconnected session always requires an explicit new Connect.
type Session struct {
	client   *ssh.Client
	target   endpoint
	lifetime context.Context
	cancel   context.CancelFunc
	once     sync.Once
	busy     chan struct{}
}

// Connect validates the host key, authentication and SFTP before handing
// ownership to the caller. The request context governs only establishment.
func Connect(ctx context.Context, s Server) (*Session, error) {
	client, err := connect(ctx, s)
	if err != nil {
		return nil, err
	}
	if err := runSFTP(ctx, client, connectTimeout, func() { client.Close() }, checkSFTP); err != nil {
		client.Close()
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	session := &Session{
		client: client, target: targetOf(s), lifetime: lifetime,
		cancel: cancel, busy: make(chan struct{}, 1),
	}
	go keepalive(lifetime, client)
	go func() {
		client.Wait()
		session.Close()
	}()
	return session, nil
}

func (s *Session) Close() {
	if s == nil || s.client == nil {
		return
	}
	s.once.Do(func() {
		s.cancel()
		s.client.Close()
	})
}

func (s *Session) Online() bool {
	return s != nil && s.lifetime != nil && s.lifetime.Err() == nil
}

// Serialize transfers so a timeout cannot interrupt another file transaction
// or allow a read to see an intermediate state. Waiting is cancelable.
func (s *Session) transfer(ctx context.Context, timeout time.Duration, fn func(*sftp.Client) error) error {
	select {
	case <-ctx.Done():
		return contextErr(ctx)
	case <-s.lifetime.Done():
		return errOffline
	case s.busy <- struct{}{}:
		defer func() { <-s.busy }()
	}
	if !s.Online() {
		return errOffline
	}
	return runSFTP(ctx, s.client, timeout, s.Close, fn)
}

func (s *Session) ReadFiles(ctx context.Context, paths []string) (Files, error) {
	if !s.Online() {
		return nil, errOffline
	}
	return readFiles(ctx, paths, s.transfer)
}

func (s *Session) WriteFiles(ctx context.Context, before, after Files) error {
	if !s.Online() {
		return errOffline
	}
	return writeFiles(ctx, s.target, before, after, s.transfer)
}
