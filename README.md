![Relay · 通过 SSH 切换 Agent 配置](docs/relay.svg)

# Relay Switch

在自己的电脑上管理多台开发服务器的 Claude Code、Codex、OpenCode 和 Gemini CLI。选择服务器和一份配置，预览远端文件，再通过 SFTP 部署。需要让多个 Agent 共用一组模型时，可让它们通过 SSH 反向隧道使用本机网关。

[下载最新版](https://github.com/Stephen2974/relay-switch/releases/latest) · [网关接入](docs/gateway.md) · [数据与恢复](docs/operations.md) · [设计参考](docs/design.md) · [构建和测试](docs/development.md)

## 开始使用

**Go 单文件程序，内置 TypeScript + React 控制台。** 运行时只需浏览器。下载与你本机匹配的版本，远端服务器无需安装 Relay。

| 本机系统 | x64 / Intel | ARM64 |
| --- | --- | --- |
| Windows | [下载 EXE](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-Windows-x64.exe) | — |
| Linux | [下载 tar.gz](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-Linux-x64.tar.gz) | [下载 tar.gz](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-Linux-arm64.tar.gz) |
| macOS | [下载 tar.gz](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-macOS-x64.tar.gz) | [Apple Silicon](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-macOS-arm64.tar.gz) |

Windows 双击运行。macOS 和 Linux 解压后从终端启动，下面以 Linux x64 为例。

```sh
tar -xzf Relay-Linux-x64.tar.gz
./relay-switch
```

程序会打开[本机控制台](http://127.0.0.1:17430)。请保留终端窗口，按 `Ctrl+C` 停止服务。管理端口 17430 和网关端口 17431 只绑定 IPv4 回环地址。可通过 `--port`、`--gateway-port`、`--data-dir` 和 `--no-browser` 自定义启动行为。

发布包未使用开发者证书签名，macOS 未公证。请核对[发布页校验值](https://github.com/Stephen2974/relay-switch/releases/latest/download/SHA256SUMS.txt)。Windows 可使用 `Get-FileHash .\Relay-Windows-x64.exe`，Linux 可使用 `sha256sum`，macOS 可使用 `shasum -a 256`。从 v0.1.0 升级前请退出旧程序并[备份保险库](docs/operations.md)。

### 第一次部署

1. 创建本地保险库，设置至少 8 个字符的主密码。建议用密码管理器生成并保存长密码，Relay 没有密码找回服务。
2. 在「远程部署」中添加服务器。填写 SSH 地址、用户、端口，选择 SSH Agent、本机私钥或密码。读取指纹后，通过服务器控制台或管理员独立核对 SHA256，再保存并测试连接。
3. 新建配置，选择 Agent 和部署方式。已有配置可以直接拖入文件编辑器。使用网关时先添加供应商与路由组，这些操作也可以在新建配置窗口中完成。
4. 核对目标用户、服务器、文件路径及脱敏预览，确认后部署。重启远端 Agent 以加载新配置。需要撤销时，在「部署历史」找到对应的生效记录，点击「回滚」。

| 部署方式 | 适用场景 | 远端凭据 | 本机关闭后 |
| --- | --- | --- | --- |
| 自定义文件 | 按原文切换自己的配置 | 文件中提供的凭据 | 取决于文件中的端点 |
| 直连供应商 | 远端独立调用模型 | 供应商 API Key | 可继续直连 |
| 网关路由 | 共用上游、切换模型、故障转移 | 每次部署新发的单路由密钥 | 暂停，待本机解锁并恢复隧道 |

### 配置写入位置

| Agent | 远端文件 | 直连协议 |
| --- | --- | --- |
| Claude Code | `~/.claude/settings.json` | Anthropic Messages |
| Codex | `~/.codex/config.toml`，自定义模式可另选 `~/.codex/auth.json` | OpenAI Responses |
| OpenCode | `~/.config/opencode/opencode.json` | OpenAI Chat Completions |
| Gemini CLI | `~/.gemini/.env`、`~/.gemini/settings.json` | Gemini 原生接口 |

自动配置会先合并选填的额外设置，再写入受管理的模型、端点和认证字段。**自定义模式完整替换所选文件**，留空的第二个文件不写入。每个文件限 256 KiB，使用 UTF-8，仅支持严格 JSON、TOML 或 .env。预览隐藏大部分字符串，编辑原文时可能看到密钥。

目标是已有 Agent 和 SSH/SFTP 服务的 Linux 或类 Unix 服务器。Relay 使用 SSH 账号的 SFTP 初始目录，不安装、升级或远程执行 Agent，也不需要 sudo。默认配置路径、代理行为和版本差异见[使用说明](docs/operations.md)。

## 让 Codex 使用一组兼容 Chat Completions 的模型

在「供应商」添加两个实际可用的 Chat Completions 端点与对应 API Key。可选 OpenAI、Anthropic、Gemini、DeepSeek、Ollama 预设或自定义端点。创建名为 `coding` 的路由组，为每个目标手动填写或从供应商获取模型 ID。把主用模型放在第一位，选择「优先级故障转移」。新建 Codex 配置，选择「网关路由」和 `coding`，部署到目标主机。

```text
远端 Codex → 远端 127.0.0.1:17431
                    │
               SSH 反向隧道
                    │
             本机 Relay 网关 → coding → 主模型
                                    ↳ 备用模型
```

之后在路由组内更换目标，下一次请求就会读取新设置。切换使用不同协议或不同账号时，建议新开 Agent 会话，避免复用仅原供应商能识别的上下文。网关支持 Responses、Chat Completions 和 Messages 之间常用文本、图像输入、客户端函数调用及 SSE 流式事件转换。Gemini 当前只支持原生路由。详细边界见[网关说明](docs/gateway.md)。

## 先用临时环境试跑

如果暂时没有可用的服务器和 API Key，可以在源码目录使用 Go 1.27+ 运行以下命令。演示程序会打印本机临时 SSH 端口、主机指纹、随机凭据和两个模型端点，正常退出时会清理临时主目录。

```sh
go run ./cmd/relay-demo
```

在 Relay 中使用以上临时参数。把演示程序打印的「隧道端口」填入服务器的「SSH 反向隧道」中，避免和本机网关占用同一个端口。将「模拟 503」排在正常端点前面，使用 `demo-model` 发起[网关请求](docs/gateway.md)，即可观察故障转移。

## 实现和参考

Relay 使用 Go 标准库、x/crypto/ssh、pkg/sftp 和 TypeScript + React。参考了 [CC Switch](https://github.com/farion1231/cc-switch) 的配置切换、[Magpie](https://usemagpie.ai/docs/zh/start) 的模型分组与 [LiteLLM](https://docs.litellm.ai/docs/routing) 的故障转移策略。[设计说明](docs/design.md)介绍实现和取舍。本项目独立实现，未附带任何供应商账号或模型额度。

配置字段参考 [Claude Code](https://code.claude.com/docs/en/llm-gateway)、[Codex](https://developers.openai.com/codex/config-reference/)、[OpenCode](https://opencode.ai/docs/providers/) 和 [Gemini CLI](https://geminicli.com/docs/reference/configuration/) 的官方文档。发布附件中的 `THIRD_PARTY_NOTICES.txt` 收录随包依赖的声明。
