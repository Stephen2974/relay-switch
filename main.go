// Relay serves the embedded TypeScript interface and the inference gateway on
// separate loopback ports. No runtime downloads or external web assets.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/Stephen2974/relay-switch/internal/control"
	"github.com/gofrs/flock"
)

const version = "0.2.0"

//go:embed web/dist
var resources embed.FS

func browser(addr string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", addr)
	case "darwin":
		cmd = exec.Command("open", addr)
	default:
		cmd = exec.Command("xdg-open", addr)
	}
	if err := cmd.Run(); err != nil {
		fmt.Println("请手动打开", addr)
	}
}

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	adminPort := flag.Int("port", 17430, "管理端口")
	gatewayPort := flag.Int("gateway-port", 17431, "本地网关端口")
	dataDir := flag.String("data-dir", filepath.Join(home, ".relay-switch"), "保险库目录")
	quiet := flag.Bool("no-browser", false, "不自动打开浏览器")
	showVersion := flag.Bool("version", false, "显示版本号")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if *adminPort < 1 || *adminPort > 65535 || *gatewayPort < 1 || *gatewayPort > 65535 || *gatewayPort == *adminPort {
		return errors.New("请指定两个不同的有效端口")
	}
	if err := os.MkdirAll(*dataDir, 0700); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(*dataDir, "relay.lock"))
	held, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !held {
		return errors.New("此数据目录已由其他 Relay 进程使用")
	}
	defer lock.Close()
	static, err := fs.Sub(resources, "web/dist")
	if err != nil {
		return err
	}
	if _, err = fs.Stat(static, "index.html"); err != nil {
		return errors.New("缺少界面资源，请先构建 web 项目")
	}
	listen := func(port int) (net.Listener, error) {
		return net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	}
	ui, err := listen(*adminPort)
	if err != nil {
		return err
	}
	defer ui.Close()
	api, err := listen(*gatewayPort)
	if err != nil {
		return err
	}
	defer api.Close()

	svc := control.New(*dataDir, *gatewayPort)
	defer svc.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serve := func(handler http.Handler) *http.Server {
		return &http.Server{Handler: handler,
			ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 90 * time.Second,
			MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0),
			BaseContext: func(net.Listener) context.Context { return ctx },
		}
	}
	admin := serve(svc.Handler(*adminPort, static))
	proxy := serve(svc.Gateway)
	failed := make(chan error, 2)
	go func() { failed <- admin.Serve(ui) }()
	go func() { failed <- proxy.Serve(api) }()
	url := "http://" + ui.Addr().String()
	fmt.Printf("\n  Relay %s   %s\n  Gateway      http://%s\n\n  保留此窗口以维持 SSH 隧道和网关，按 Ctrl+C 停止服务。\n\n", version, url, api.Addr())
	if !*quiet {
		go browser(url)
	}
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	stop()
	drain, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = admin.Shutdown(drain)
	_ = proxy.Shutdown(drain)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Relay 启动失败。", err)
		os.Exit(1)
	}
}
