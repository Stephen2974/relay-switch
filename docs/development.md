# 开发、测试与打包

[返回首页](../README.md) · [工作区与恢复](operations.md) · [网关接入](gateway.md)

Relay Switch 使用 Go、Wails **3.1.0** 和 React / TypeScript。桌面窗口直接载入程序内嵌的 `web/dist`，通过 `web/src/native.ts` 调用 Go 的 `Desktop.Request`。**没有 Web 管理服务器**，无需打开浏览器或启动 Vite。唯一的常驻 HTTP 监听器是模型网关，默认地址为 `127.0.0.1:17431`。端口被占用时仍可使用本机文件切换。

## 运行环境

三个平台都提供 x64 和 ARM64 构建。运行发布版无需安装 Go、Node.js 或 Wails CLI。应用需要本机图形桌面，远端服务器只需提供 SSH 和 SFTP，使用网关时还需允许反向端口转发。

| 平台 | 本项目构建标签 | 桌面运行条件 |
| --- | --- | --- |
| Windows | `production` | Windows 10 或更新版本，安装 [Microsoft Edge WebView2 Runtime](https://developer.microsoft.com/en-us/microsoft-edge/webview2/)。只有 Windows 支持用当前用户的 DPAPI 记住主密码。 |
| macOS | `production,purego` | [Go 1.27 要求 macOS 13 Ventura 或更新版本](https://go.dev/doc/go1.27#darwin)。使用系统 AppKit 与 WebKit。 |
| Linux | `production,purego,gtk3` | glibc、图形会话、会话 D-Bus、GTK 3.24 和 WebKit2GTK **4.1**。托盘显示取决于桌面环境，应用不提供关闭窗口后驻留选项。 |

Linux 构建会加载 [`libwebkit2gtk-4.1.so.0`](https://github.com/wailsapp/wails/blob/v3.1.0/v3/pkg/application/linux_purego_gtk3_shims.go)，仅安装 WebKit2GTK 4.0 或 WebKitGTK 6.0 无法满足这一依赖。以 Debian 12 为例，安装 [`libwebkit2gtk-4.1-0`](https://packages.debian.org/bookworm/libwebkit2gtk-4.1-0) 会一并拉取 GTK 3、JavaScriptCore、GLib 和 libsoup 3 等运行库。

[Wails 3.1.0 的 macOS 与 Linux 纯 Go 后端](https://v3.wails.io/blog/wails-v3-1-released/)仍处于实验阶段。**本项目尚未在 macOS、Linux 实机验收窗口、托盘和文件选择器。** 跨平台构建和归档检查只验证产物。

## 从源码构建

在仓库根目录使用 Go 1.27+、Node.js 24+ 和 npm。以下命令可在终端运行，Windows PowerShell 如受执行策略限制，可将 `npm` 换成 `npm.cmd`。

```sh
go mod download
go mod verify
npm --prefix web ci
npm --prefix web run build
```

根包通过 `go:embed` 读取 `web/dist` 和 `assets/relay.png`。首次构建或测试根包前需生成界面，修改前端后需重建界面和应用。以下示例同时设置构建标签，后面的测试可沿用。

**Windows PowerShell**

```powershell
$env:CGO_ENABLED = '0'
$tags = 'production'
go build -trimpath -buildvcs=false "-tags=$tags" '-ldflags=-H windowsgui' -o relay-switch.exe .
```

**macOS / Linux**

```sh
export CGO_ENABLED=0
tags=production,purego
if [ "$(uname -s)" = Linux ]
then
  tags=production,purego,gtk3
fi
go build -trimpath -buildvcs=false -tags="$tags" -o relay-switch .
```

## 隔离验收本机与远端

**测试时同时传入 `--agent-home` 和 `--data-dir`。** 前者指定本机 Agent 的主目录，必须预先创建。后者只隔离保险库和应用数据。省略前者仍会访问当前用户的真实 Agent 配置。每次使用新的测试目录，避免激活已运行的同一实例。

```powershell
$trial = Join-Path $PWD ".local\trial-$([guid]::NewGuid().ToString('N'))"
New-Item -ItemType Directory -Path "$trial\home" -Force | Out-Null
Write-Host $trial
.\relay-switch.exe --agent-home "$trial\home" --data-dir "$trial\data" --gateway-port 27431
```

```sh
trial=$(mktemp -d) || exit 1
mkdir -m 700 "$trial/home"
printf '%s\n' "$trial"
./relay-switch --agent-home "$trial/home" --data-dir "$trial/data" --gateway-port 27431
```

1. 确认工作区显示「本机」。用测试密码建立保险库，保存一份 Codex 自定义配置 `model = "demo"`，预览后切换。检查测试目录里的 `home/.codex/config.toml`，记下内容。
2. 在另一终端运行 `go run ./cmd/relay-demo`。它仅在回环地址启动临时 SSH/SFTP 服务和模拟上游。在「连接服务器」里使用终端打印的主机、端口、用户名、密码和隧道端口，逐字核对 SHA256 主机指纹。
3. 在「供应商」添加两条 Chat Completions 记录，使用演示 API Key，分别填入「模拟 503」和「基础地址」。建立别名为 `coding` 的「优先级故障转移」路由，按上述顺序添加两个 `demo-model` 目标。将远端 Codex 切换到这条路由，检查隧道已连接且本机测试文件未变。
4. 按[调用示例](gateway.md#让其他应用调用网关)创建仅限演示路由的网关密钥，将示例端口换成 `27431`，运行 `node relay-check.mts --generate`。预期收到 `Relay demo OK`，在「网关」可看到首个上游 503 后切换成功。只获取模型列表不会触发模拟故障。
5. 在远端「记录」撤销切换，检查演示目录的原始注释仍在。返回本机，单独撤销本机切换。退出桌面程序后在演示终端按 `Ctrl+C` 清理模拟服务器。桌面测试目录由你保留或删除。

## 自动化测试

在设置过 `$tags` 的同一终端执行。SDK 测试使用独立的 npm 锁文件和官方 OpenAI、Anthropic SDK，对三种协议间的六个转换方向分别验证 JSON、SSE 和工具参数。

```sh
npm --prefix web test
go vet "-tags=$tags" ./...
go test "-tags=$tags" -count=1 ./...
npm --prefix tests/sdk ci
npm --prefix tests/sdk run check
npm --prefix tests/sdk test
```

- `tests/release_test.go` 中的 `TestRelease` 在进程内验证桌面请求协议，使用临时主目录、真实回环 SSH/SFTP 和模拟上游，覆盖工作区隔离、反向隧道、故障转移、流式响应、撤销与锁定。它不驱动桌面窗口。
- 将 `RELAY_TEST_BINARY` 设为本机可运行程序的绝对路径后，`go test -count=1 -v ./tests` 还会启动该程序并检查 `--version`。
- 可选的客户端实测接受 `RELAY_CODEX_BIN`、`RELAY_CLAUDE_BIN`、`RELAY_OPENCODE_BIN` 的可执行文件绝对路径。Windows 需提供原生 EXE。Gemini 使用 Node.js 24 和官方 CLI，`RELAY_GEMINI_JS` 指向临时安装的 `node_modules/@google/gemini-cli/bundle/gemini.js` 绝对路径。
- 运行 `go test -tags=cli -count=1 -v -run '^TestNative(Agent|Gemini)' ./internal/gateway`。未指定的客户端会跳过。测试在临时主目录中调用真实客户端，使用模拟模型和回环地址。客户端兼容性取决于版本，这些测试不能验证真实上游的计费、授权和配额。

## 构建完整发布包

在 Windows x64、PowerShell 7.3+ 和上述开发环境中运行下列命令。脚本会重新安装两套 npm 依赖，请先停止占用它们的开发进程。

```powershell
pwsh -NoProfile -File ./scripts/release.ps1
```

脚本验证 Go 模块，构建前端，运行前端、SDK 和 Go 测试，再生成第三方声明和六个桌面程序。中间文件位于 `.local/relay-release/v版本号/`。脚本通过 `RELAY_TEST_RELEASE_DIR` 检查各目标的架构与标签、Windows GUI 子系统及资源，另行验证 x64 EXE 的版本输出。

最终复制到 `dist/v版本号/` 的八项文件包括两个 Windows EXE、两个 Linux 和两个 macOS 的 `.tar.gz`、`THIRD_PARTY_NOTICES.txt`、`SHA256SUMS.txt`。Linux 归档的入口是 `relay-switch`，macOS 归档含 `Relay Switch.app`。脚本不上传文件，也不执行开发者证书签名或 macOS 公证。

**复现时请核对以下输入。**

- 固定源码、Go 补丁版本、Node.js 和 npm 版本，保留 `go.mod`、`go.sum`、两份 `package-lock.json` 及仓库换行规则。Go 的 Wails 与 npm 的 `@wailsio/runtime` 版本需一致。
- Windows 构建用 `go-winres@v0.3.3` 将 `assets/relay.ico`、`assets/relay.manifest` 和版本信息编译为仓库根目录的双架构 `.syso`。直接执行 `go build` 会复用已有资源，更新资源后需重跑脚本。macOS 图标从 256×256 的 `assets/relay.png` 封装。升级版本时同步检查 `main.go`、manifest 的四段版本号与发布测试的预期值。
- 脚本采用 `-trimpath`、`-buildvcs=false` 和空构建 ID。打包器固定归档顺序、时间及文件权限。README、`docs/*.md`、`docs/relay.svg` 和依赖声明也会改变归档哈希。核对两次构建时应比较相同输入生成的 `SHA256SUMS.txt`。
