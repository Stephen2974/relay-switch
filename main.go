// Relay Switch is a desktop app. Only the optional inference gateway
// listens on loopback. Management is private to the embedded native window.
package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Stephen2974/relay-switch/internal/control"
	"github.com/gofrs/flock"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const version = "0.3.0"
const appID = "io.github.Stephen2974.RelaySwitch"

//go:embed all:web/dist
var resources embed.FS

//go:embed assets/relay.png
var icon []byte

// Desktop is the complete service exposed to the embedded TypeScript view.
// Only typed opcodes are accepted. No filesystem, shell or network passthrough.
type Desktop struct {
	app        *application.App
	window     *application.WebviewWindow
	core       *control.Service
	port       int
	server     *http.Server
	background atomic.Bool
	quitting   atomic.Bool
	mu         sync.Mutex
}

func (d *Desktop) Request(ctx context.Context, op, payload string) control.Response {
	if d.quitting.Load() {
		return control.Response{Status: http.StatusServiceUnavailable, Data: map[string]any{"detail": "应用正在退出。"}}
	}
	res := d.core.Call(ctx, op, payload)
	if op == "state" && res.Status == 200 {
		res.Data["platform"] = runtime.GOOS
		res.Data["version"] = version
	}
	return res
}

func (d *Desktop) PickIdentity() (string, error) {
	file, err := d.app.Dialog.OpenFile().SetTitle("选择 SSH 私钥").PromptForSingleSelection()
	if err != nil {
		return "", errors.New("无法打开文件选择器。")
	}
	return file, nil
}

func (d *Desktop) Background(enabled bool) {
	d.background.Store(enabled && runtime.GOOS != "linux")
}

func (d *Desktop) Quit() {
	d.quitting.Store(true)
	d.app.Quit()
}

func (d *Desktop) RetryGateway() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.quitting.Load() {
		return false
	}
	if d.server != nil {
		return true
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", d.port))
	if err != nil {
		d.core.SetGatewayAvailable(false)
		return false
	}
	server := &http.Server{
		Handler:           d.core.Gateway,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 90 * time.Second,
		MaxHeaderBytes: 64 << 10, ErrorLog: slog.NewLogLogger(slog.NewTextHandler(io.Discard, nil), slog.LevelError),
	}
	d.server = server
	d.core.SetGatewayAvailable(true)
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			d.mu.Lock()
			if d.server == server {
				d.server = nil
				d.core.SetGatewayAvailable(false)
			}
			d.mu.Unlock()
		}
	}()
	return true
}

func (d *Desktop) shutdown() {
	d.quitting.Store(true)
	// A gateway retry can be holding d.mu while awaiting a service update.
	// Cancel a stalled read before waiting for the listener mutex.
	d.core.Close()
	d.mu.Lock()
	if d.server != nil {
		_ = d.server.Close()
		d.server = nil
	}
	d.mu.Unlock()
}

func (d *Desktop) show() {
	w := d.window
	if w == nil {
		return
	}
	w.Show()
	if w.IsMinimised() {
		w.UnMinimise()
	}
	w.Focus()
}

func (d *Desktop) configureWindow() {
	d.window = d.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name: "relay", Title: "Relay Switch", Width: 1080, Height: 728, MinWidth: 820, MinHeight: 560,
		URL: "/", Frameless: runtime.GOOS == "windows", BackgroundColour: application.NewRGB(245, 245, 247),
		Windows: application.WindowsWindow{DisableMenu: true},
		Mac:     application.MacWindow{TitleBar: application.MacTitleBarHiddenInset},
	})
	d.window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if d.background.Load() && !d.quitting.Load() {
			e.Cancel()
			d.window.Hide()
		}
	})
	tray := d.app.SystemTray.New()
	tray.SetIcon(icon)
	tray.SetTooltip("Relay Switch")
	menu := d.app.NewMenu()
	menu.Add("显示 Relay Switch").OnClick(func(*application.Context) { d.show() })
	menu.Add("快速切换…").OnClick(func(*application.Context) { d.show(); d.window.EmitEvent("relay:command", "switch") })
	menu.Add("连接服务器…").OnClick(func(*application.Context) { d.show(); d.window.EmitEvent("relay:command", "connect") })
	menu.AddSeparator()
	menu.Add("锁定保险库").OnClick(func(*application.Context) {
		go func() {
			res := d.core.Call(context.Background(), "lock", "{}")
			if res.Status != 200 && res.Status != 401 {
				d.window.EmitEvent("relay:command", "lock-warning")
			} else {
				d.window.EmitEvent("relay:command", "locked")
			}
		}()
	})
	menu.Add("退出 Relay Switch").OnClick(func(*application.Context) { d.Quit() })
	tray.SetMenu(menu)
	if runtime.GOOS == "windows" {
		tray.OnClick(d.show)
		tray.OnRightClick(func() { tray.OpenMenu() })
	}
}

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	gatewayPort := flag.Int("gateway-port", 17431, "本机模型网关端口")
	dataDir := flag.String("data-dir", filepath.Join(home, ".relay-switch"), "本机保险库目录")
	agentHome := flag.String("agent-home", home, "本机 Agent 的用户主目录")
	showVersion := flag.Bool("version", false, "显示版本号")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if *gatewayPort < 1 || *gatewayPort > 65535 {
		return errors.New("请指定有效的网关端口")
	}
	dir, err := filepath.Abs(*dataDir)
	if err != nil {
		return err
	}
	root, err := filepath.Abs(*agentHome)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return errors.New("本机 Agent 目录不存在或无法访问")
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	// The executable must always serve the exact files it was built with.
	_ = os.Unsetenv("FRONTEND_DEVSERVER_URL")
	ui, err := fs.Sub(resources, "web/dist")
	if err != nil {
		return err
	}
	if _, err = fs.Stat(ui, "index.html"); err != nil {
		return errors.New("请先构建桌面界面")
	}
	d := &Desktop{port: *gatewayPort, core: control.New(dir, root, *gatewayPort)}
	var once sync.Once
	stop := func() { once.Do(d.shutdown) }
	defer stop()
	hash := sha256.Sum256([]byte(dir))
	d.app = application.New(application.Options{
		Name: "Relay Switch", Description: "Code Agent 配置切换与模型网关", Icon: icon,
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Services: []application.Service{application.NewService(d)},
		Assets:   application.AssetOptions{Handler: application.BundledAssetFileServer(ui), DisableLogging: true},
		Mac:      application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		Windows:  application.WindowsOptions{WebviewUserDataPath: filepath.Join(dir, "WebView2")},
		SingleInstance: &application.SingleInstanceOptions{
			// Linux uses this as a D-Bus name. No segment may start with a digit.
			UniqueID:               fmt.Sprintf("%s.d%x", appID, hash[:8]),
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { d.show() },
		},
		OnShutdown: stop,
	})
	lock := flock.New(filepath.Join(dir, "relay.lock"))
	held, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !held {
		return errors.New("此数据目录已由其他 Relay 进程使用。请先退出旧版")
	}
	defer lock.Close()
	d.RetryGateway()
	d.core.AutoUnlock(context.Background())
	d.configureWindow()
	return d.app.Run()
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Relay Switch 启动失败。", err)
		startupError(err.Error())
		os.Exit(1)
	}
}
