# 开发、测试与打包

[返回首页](../README.md) · [设计说明](design.md)

开发需要 Go 1.27+、Node.js 22.12+ 和 npm。发布构建使用 Windows x64、Go 1.27.5 和 Node.js 24。依赖版本记录在 `go.mod`、`go.sum` 和 `web/package-lock.json` 中。运行发布版无需安装这些工具。

## 从源码启动

```sh
go mod download
go mod verify
npm --prefix web ci
npm --prefix web run build
go run . --data-dir .local/dev
```

`go:embed` 在编译时读取 `web/dist`，因此首次构建、测试或运行根包前必须构建一次前端。修改界面后请重新构建前端和可执行程序。开发时也可运行 `go run . --no-browser --data-dir .local/dev`，另开终端执行 `npm --prefix web run dev`，访问 `http://127.0.0.1:5173`。Vite 只为该本地来源代理管理请求，后端使用默认端口 17430。

| 目录 | 主要职责 |
| --- | --- |
| `main.go` | 两个独立回环监听器、进程互斥、信号退出、内嵌界面 |
| `internal/control` | 本机会话、目录校验、模型发现、预览、部署日志和回滚链 |
| `internal/profiles` | JSON、TOML、环境文件解析，Agent 配置渲染与脱敏 |
| `internal/vault` | 保险库加密认证、文件替换及外部变更检测 |
| `internal/remote` | SSH 身份验证、SFTP 暂存与反向隧道 |
| `internal/gateway` | 密钥范围、路由选择、协议转换、流式事件和用量统计 |
| `web/src` | TypeScript + React 控制台、编辑器和交互测试 |

## 自动化验证

```sh
npm --prefix web test
npm --prefix web audit
go vet ./...
go test -count=1 ./...
```

测试使用临时目录、回环端口、合成凭据和模拟模型。Windows 上由 SFTP 测试适配器模拟 POSIX 权限位。`internal/control/testdata/legacy.b64` 是用 v0.1.0 和虚构数据制作的加密迁移样本。要在界面手动试用 SSH 和 503 故障转移，另开终端执行 `go run ./cmd/relay-demo`，按[演示指引](../README.md#先用临时环境试跑)操作。

已安装 Codex 或 Claude Code 的原生可执行程序时，可以提供一个或两个绝对路径。可选测试在临时主目录里启动真实 CLI，使用回环地址的模拟上游。

```sh
RELAY_CODEX_BIN=/absolute/path/to/codex RELAY_CLAUDE_BIN=/absolute/path/to/claude \
  go test -tags=cli ./internal/gateway -run TestNativeAgent -count=1 -v
```

### 使用官方 TypeScript SDK 测试六个协议转换方向

这个可选测试需要 Node.js 24+ 和 Go 1.27+。独立的 `tests/sdk/package-lock.json` 固定 OpenAI、Anthropic SDK 和类型检查依赖。Go 测试启动临时 HTTP 网关与三种模拟上游，SDK 分别读取 JSON 和 SSE，核对文本、函数名与工具参数。测试结束后自动停止临时服务。

```sh
npm --prefix tests/sdk ci --ignore-scripts
npm --prefix tests/sdk run check
npm --prefix tests/sdk test
```

## 本机构建与验收

完成依赖安装及前端构建后，在 Linux 或 macOS 上运行以下命令。

```sh
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w" -o relay-switch .
RELAY_TEST_BINARY="$PWD/relay-switch" go test -count=1 -v ./tests
```

Windows PowerShell 命令如下。`rsrc` 只用于嵌入程序图标，手动编译时可选。

```powershell
$env:CGO_ENABLED = '0'
go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico assets/relay.ico -o relay_windows_amd64.syso
go build -trimpath -buildvcs=false '-ldflags=-s -w' -o relay-switch.exe .
$env:RELAY_TEST_BINARY = (Resolve-Path .\relay-switch.exe).Path
go test -count=1 -v ./tests
```

指定 `RELAY_TEST_BINARY` 后，验收测试会启动待测程序，使用独立数据目录和临时端口检查内嵌资源、保险库、SSH 指纹、模型发现、SFTP 部署、隧道、503 切换、流式协议转换、回滚与锁定。未指定时跳过该测试。

## 完整发布包

在 Windows x64 和 PowerShell 7.3+ 上运行 `pwsh -NoProfile -File ./scripts/release.ps1`。脚本安装锁定依赖、检查 Go 模块、构建前端、运行测试，随后打包 Windows x64、本机验收、交叉编译 Linux 和 macOS 的 amd64 与 arm64 版本。最后调用 `cmd/relay-notices` 和 `cmd/relay-package` 生成依赖声明、带可执行权限的归档及校验文件。产物位于 `dist/v版本号/`。脚本不上传文件。只发布 EXE、四份 tar.gz、`THIRD_PARTY_NOTICES.txt` 和 `SHA256SUMS.txt`。
