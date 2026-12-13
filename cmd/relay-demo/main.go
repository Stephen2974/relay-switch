// Command relay-demo starts a temporary SSH/SFTP server and a dummy Chat
// Completions provider for manually testing the UI without real credentials.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Stephen2974/relay-switch/internal/testssh"
)

func run() error {
	home, err := os.MkdirTemp("", "relay-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	if err := os.Mkdir(filepath.Join(home, ".codex"), 0700); err != nil {
		return err
	}
	initial := "# This comment should survive a merge.\nmodel_reasoning_effort = \"high\"\n"
	if err := os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte(initial), 0600); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	host, err := testssh.Listen(home, testssh.Options{})
	if err != nil {
		return err
	}
	defer host.Close()
	key := "demo-" + rand.Text()
	provider := http.Server{
		Handler: testssh.ChatUpstream(key), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); provider.Close() }()
	s, base := host.Server, "http://"+listener.Addr().String()
	fmt.Printf("本机演示环境，仅使用临时凭据。按 Ctrl+C 停止并清理临时目录。\n\n"+
		"SSH 主机   %s\nSSH 端口   %d\n用户名     %s\n密码       %s\n主机指纹   %s\n隧道端口   %d\n模拟主目录 %s\n\n"+
		"协议       Chat Completions (chat)\n基础地址   %s/v1\n模拟 503   %s/unavailable/v1\nAPI Key    %s\n模型       demo-model\n",
		s.Host, s.Port, s.Username, s.Password, s.Fingerprint, s.TunnelPort, home, base, base, key)
	if err := provider.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
