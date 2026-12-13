package remote_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/remote"
	"github.com/Stephen2974/relay-switch/internal/testssh"
	"golang.org/x/crypto/ssh"
)

const (
	config = ".codex/config.toml"
	auth   = ".codex/auth.json"
)

func str(s string) *string { return &s }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func rejected(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("expected error containing %q, got %v", want, err)
	}
}

func TestPinsBeforeAuth(t *testing.T) {
	host := testssh.New(t)
	s := host.Server
	pin, err := remote.Probe(t.Context(), s.Host, s.Port)
	check(t, err)
	if pin != s.Fingerprint {
		t.Fatalf("unexpected fingerprint %q", pin)
	}
	for _, wrong := range []string{"", "SHA256:invalid"} {
		bad := s
		bad.Fingerprint = wrong
		rejected(t, remote.Check(t.Context(), bad), "指纹")
	}
	if host.PasswordCalls.Load() != 0 {
		t.Fatal("sent credentials before confirming the host key")
	}
	check(t, remote.Check(t.Context(), s))
	s.Password = "sensitive-wrong-password"
	err = remote.Check(t.Context(), s)
	rejected(t, err, "认证")
	if strings.Contains(err.Error(), s.Password) {
		t.Fatal("password reflected in error")
	}
}

func TestEncryptedPrivateKey(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	check(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	check(t, err)
	host := testssh.New(t, testssh.Options{PublicKey: signer.PublicKey()})
	s := host.Server
	s.Auth, s.KeyPath, s.Passphrase = "key", filepath.Join(t.TempDir(), "id"), "test-key-passphrase"
	block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "ephemeral", []byte(s.Passphrase))
	check(t, err)
	check(t, os.WriteFile(s.KeyPath, pem.EncodeToMemory(block), 0600))
	check(t, remote.Check(t.Context(), s))
	s.Passphrase = "wrong"
	rejected(t, remote.Check(t.Context(), s), "私钥")
	s.KeyPath = "//remote/share/id"
	rejected(t, remote.Check(t.Context(), s), "本机")
	if host.PasswordCalls.Load() != 0 {
		t.Fatal("unexpected fallback to password auth")
	}
}

func TestSFTPRoundTrip(t *testing.T) {
	host := testssh.New(t)
	ctx := t.Context()
	const other = ".config/opencode/opencode.json"
	paths := []string{config, auth, other}
	before := remote.Files{config: nil, auth: nil, other: nil}
	after := remote.Files{config: str("model = \"模型\"\r\n"), auth: str("{}"), other: str("")}
	assertFiles := func(want remote.Files) {
		t.Helper()
		got, err := remote.ReadFiles(ctx, host.Server, paths)
		check(t, err)
		if !reflect.DeepEqual(got, want) {
			t.Fatal("configuration contents differ")
		}
	}
	assertFiles(before)
	entries, err := os.ReadDir(host.Home)
	check(t, err)
	if len(entries) > 0 {
		t.Fatal("preview modified the server")
	}
	check(t, remote.WriteFiles(ctx, host.Server, before, after))
	assertFiles(after)
	check(t, remote.WriteFiles(ctx, host.Server, after, after))
	updated := remote.Files{config: str("model = \"next\"\n"), auth: nil, other: str("")}
	check(t, remote.WriteFiles(ctx, host.Server, after, updated))
	assertFiles(updated)
	check(t, remote.WriteFiles(ctx, host.Server, updated, before))
	assertFiles(before)
}

func TestValidation(t *testing.T) {
	ctx := t.Context()
	for _, name := range []string{"/.codex/auth.json", ".codex/../other", ".ssh/config", ".codex\\auth.json"} {
		_, err := remote.ReadFiles(ctx, remote.Server{}, []string{name})
		rejected(t, err, "Agent")
		err = remote.WriteFiles(ctx, remote.Server{}, remote.Files{config: nil}, remote.Files{name: str("x")})
		rejected(t, err, "Agent")
	}
	host := testssh.New(t)
	check(t, os.Mkdir(filepath.Join(host.Home, ".codex"), 0700))
	for content, reason := range map[string]string{strings.Repeat("长", 100000): "256", "\xff": "UTF-8"} {
		check(t, os.WriteFile(filepath.Join(host.Home, config), []byte(content), 0600))
		_, err := remote.ReadFiles(ctx, host.Server, []string{config})
		rejected(t, err, reason)
		rejected(t, remote.WriteFiles(ctx, host.Server, remote.Files{config: nil}, remote.Files{config: &content}), reason)
	}
}

func TestRejectSymlink(t *testing.T) {
	for _, name := range []string{".codex", config} {
		host := testssh.New(t, testssh.Options{Symlink: name})
		check(t, os.Mkdir(filepath.Join(host.Home, ".codex"), 0700))
		check(t, os.WriteFile(filepath.Join(host.Home, config), []byte("old"), 0600))
		_, err := remote.ReadFiles(t.Context(), host.Server, []string{config})
		rejected(t, err, "符号链接")
		err = remote.WriteFiles(t.Context(), host.Server, remote.Files{config: str("old")}, remote.Files{config: str("new")})
		rejected(t, err, "符号链接")
	}
}

func TestRejectPublicMode(t *testing.T) {
	host := testssh.New(t, testssh.Options{DenyPrivateMode: true})
	err := remote.WriteFiles(t.Context(), host.Server, remote.Files{auth: nil}, remote.Files{auth: str("secret")})
	rejected(t, err, "0600")
	entries, err := os.ReadDir(filepath.Join(host.Home, ".codex"))
	check(t, err)
	if len(entries) > 0 {
		t.Fatal("private files or staging directory remain")
	}
}

func TestStalePreview(t *testing.T) {
	host := testssh.New(t)
	before := remote.Files{config: nil}
	after := remote.Files{config: str("x = 1")}
	out := make(chan error, 2)
	for range 2 {
		go func() { out <- remote.WriteFiles(t.Context(), host.Server, before, after) }()
	}
	a, b := <-out, <-out
	if a != nil {
		a, b = b, a
	}
	check(t, a)
	rejected(t, b, "预览")
}

func TestRollbackOnSecondFailure(t *testing.T) {
	for _, previous := range []*string{nil, str("old")} {
		host := testssh.New(t, testssh.Options{FailRename: config})
		before := remote.Files{auth: previous, config: str("unchanged")}
		check(t, os.Mkdir(filepath.Join(host.Home, ".codex"), 0700))
		for name, value := range before {
			if value != nil {
				check(t, os.WriteFile(filepath.Join(host.Home, name), []byte(*value), 0600))
			}
		}
		err := remote.WriteFiles(t.Context(), host.Server, before, remote.Files{auth: str("new"), config: str("new")})
		rejected(t, err, "权限")
		got, err := remote.ReadFiles(t.Context(), host.Server, []string{config, auth})
		check(t, err)
		if !reflect.DeepEqual(got, before) {
			t.Fatal("failed to restore applied prefix")
		}
	}
}

func TestInterruptedHandshake(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	check(t, err)
	defer l.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	_, err = remote.Probe(ctx, "127.0.0.1", l.Addr().(*net.TCPAddr).Port)
	rejected(t, err, "超时")
}

func TestForwardedTunnel(t *testing.T) {
	destination, err := net.Listen("tcp4", "127.0.0.1:0")
	check(t, err)
	defer destination.Close()
	go func() {
		for {
			conn, err := destination.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()
	host := testssh.New(t)
	s := host.Server
	manager := remote.NewTunnels(destination.Addr().(*net.TCPAddr).Port)
	defer manager.Close()
	wait := func(status string) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			if manager.Status(s.ID) == status {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("expected state %q, got %q", status, manager.Status(s.ID))
	}
	echo := func() {
		t.Helper()
		conn, err := net.DialTimeout("tcp4", net.JoinHostPort(s.Host, strconv.Itoa(s.TunnelPort)), time.Second)
		check(t, err)
		defer conn.Close()
		check(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
		_, err = io.WriteString(conn, "test")
		check(t, err)
		buf := make([]byte, 4)
		_, err = io.ReadFull(conn, buf)
		check(t, err)
		if string(buf) != "test" {
			t.Fatalf("bad echo data %q", buf)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	check(t, manager.Start(ctx, s))
	cancel()
	wait("online")
	var calls sync.WaitGroup
	for range 5 {
		calls.Go(func() {
			if err := manager.Start(t.Context(), s); err != nil {
				t.Error(err)
			}
		})
	}
	calls.Wait()
	echo()
	host.Disconnect()
	wait("retrying")
	wait("online")
	echo()
	if host.Forwards.Load() != 2 {
		t.Fatal("duplicate or missing reverse forward")
	}
	manager.Stop(s.ID)
	wait("off")
}

func TestTunnelStartupErrors(t *testing.T) {
	host := testssh.New(t, testssh.Options{DenyForward: true})
	s := host.Server
	manager := remote.NewTunnels(17000)
	err := manager.Start(t.Context(), s)
	rejected(t, err, "隧道")
	s.Fingerprint = "wrong"
	err = manager.Start(t.Context(), s)
	rejected(t, err, "指纹")
	if manager.Status(s.ID) != "error" {
		t.Fatal("failure state missing")
	}
	manager.Close()
	if manager.Status(s.ID) != "off" {
		t.Fatal("status was not cleared")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := manager.Start(ctx, s); err == nil || errors.Is(err, context.Canceled) {
		t.Fatal("cancellation should be a safe error message")
	}
}
