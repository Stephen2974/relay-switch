package remote_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/remote"
	"github.com/Stephen2974/relay-switch/internal/testssh"
)

func TestSessionRequiresPinAndSFTP(t *testing.T) {
	host := testssh.New(t, testssh.Options{DenySFTP: true})
	s := host.Server
	s.Fingerprint = "SHA256:untrusted"
	session, err := remote.Connect(t.Context(), s)
	rejected(t, err, "指纹")
	if session != nil || host.PasswordCalls.Load() != 0 {
		t.Fatal("unverified host received credentials")
	}
	session, err = remote.Connect(t.Context(), host.Server)
	rejected(t, err, "SFTP")
	if session != nil {
		t.Fatal("SFTP unavailable but session was opened")
	}
}

func TestSessionReusesTransportAndDetectsDisconnect(t *testing.T) {
	host := testssh.New(t)
	ctx, cancel := context.WithCancel(t.Context())
	session, err := remote.Connect(ctx, host.Server)
	cancel()
	check(t, err)
	defer session.Close()
	paths := []string{auth, config}
	before, err := session.ReadFiles(t.Context(), paths)
	check(t, err)
	after := remote.Files{auth: str("{}"), config: str("name = '模型'")}
	check(t, session.WriteFiles(t.Context(), before, after))
	rejected(t, session.WriteFiles(t.Context(), before, after), "重新预览")
	actual, err := session.ReadFiles(t.Context(), paths)
	check(t, err)
	if !reflect.DeepEqual(actual, after) || !session.Online() || host.PasswordCalls.Load() != 1 {
		t.Fatal("file transfers did not use a single authenticated connection")
	}
	host.Disconnect()
	deadline := time.Now().Add(3 * time.Second)
	for session.Online() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if session.Online() {
		t.Fatal("idle disconnect undetected")
	}
	_, err = session.ReadFiles(t.Context(), paths)
	rejected(t, err, "重新连接")
	rejected(t, session.WriteFiles(t.Context(), after, before), "重新连接")
	if host.PasswordCalls.Load() != 1 {
		t.Fatal("session silently reconnected")
	}
	session.Close()
}

func TestSessionTimeout(t *testing.T) {
	host := testssh.New(t)
	session, err := remote.Connect(t.Context(), host.Server)
	check(t, err)
	defer session.Close()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = session.ReadFiles(cancelled, []string{auth})
	rejected(t, err, "取消")
	if !session.Online() {
		t.Fatal("already-cancelled request closed a healthy session")
	}
	host.PauseSFTP.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := session.ReadFiles(ctx, []string{auth})
		done <- err
	}()
	select {
	case err := <-done:
		rejected(t, err, "超时")
	case <-time.After(3 * time.Second):
		t.Fatal("stalled subsystem was not interrupted")
	}
	if session.Online() {
		t.Fatal("stalled session retained")
	}
}

func TestSessionClose(t *testing.T) {
	host := testssh.New(t)
	session, err := remote.Connect(t.Context(), host.Server)
	check(t, err)
	for _, s := range []*remote.Session{session, {}, nil} {
		s.Close()
		s.Close()
		if s.Online() {
			t.Fatal("closed session still online")
		}
		_, err := s.ReadFiles(t.Context(), []string{auth})
		rejected(t, err, "重新连接")
		rejected(t, s.WriteFiles(t.Context(), remote.Files{auth: nil}, remote.Files{auth: str("")}), "重新连接")
	}
}
