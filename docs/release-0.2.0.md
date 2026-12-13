## Relay Switch v0.2.0

Go 单文件程序内置 TypeScript + React 控制台。通过 SSH 在多台开发机上切换 Claude Code、Codex、OpenCode 和 Gemini CLI 配置，支持导入原文件、直连供应商，以及使用本机模型网关。

### 下载和启动

- **Windows x64** 下载 `Relay-Windows-x64.exe`，双击运行。
- **macOS** Apple Silicon 选 `Relay-macOS-arm64.tar.gz`，Intel 选 `Relay-macOS-x64.tar.gz`。
- **Linux** 按架构选 `Relay-Linux-x64.tar.gz` 或 `Relay-Linux-arm64.tar.gz`。
- 解压 tar.gz 后在终端运行 `./relay-switch`。程序会打开 `http://127.0.0.1:17430`。无需安装 Go、Node.js 或其他运行时。
- 请用 `SHA256SUMS.txt` 核对文件。程序未使用开发者证书签名，macOS 未公证。附带第三方依赖声明。

### 主要变化

- 改用 Go 实现控制服务、加密保险库、SSH、SFTP 和推理网关。Windows 版通过可执行程序端到端测试，Linux 和 macOS 为交叉编译构建。
- 新增 OpenAI、Anthropic、Gemini、DeepSeek 和 Ollama 预设，支持按需获取模型列表。
- 通过 SSH 反向隧道向远端提供路由组专用密钥。支持优先级故障转移、轮询、冷却、用量统计和原生 Responses 上下文绑定。
- 支持 Responses、Chat Completions、Messages 之间常用文本、图片输入、函数调用和 SSE 转换。Gemini 使用独立原生路由。
- 增强远端暂存权限检查，并在回滚和中断恢复时标明当前目标服务器和 SSH 地址。

### 升级和运行条件

从 v0.1.0 升级前请退出旧程序，备份 `~/.relay-switch/relay.vault`，再使用原主密码打开新版。远端需要已安装的 Agent、SSH 和 SFTP。网关模式还需要允许反向转发，且本机 Relay 须保持运行和解锁。直连模式会把供应商密钥写入远端。

[快速开始](https://github.com/Stephen2974/relay-switch/blob/v0.2.0/README.md) · [网关兼容范围](https://github.com/Stephen2974/relay-switch/blob/v0.2.0/docs/gateway.md) · [凭据和恢复](https://github.com/Stephen2974/relay-switch/blob/v0.2.0/docs/operations.md) · [设计参考](https://github.com/Stephen2974/relay-switch/blob/v0.2.0/docs/design.md)
