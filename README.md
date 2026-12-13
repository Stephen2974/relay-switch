# Relay Switch

在一个桌面窗口里，为 **Claude Code、Codex、Gemini CLI 和 OpenCode** 切换配置、模型与供应商。启动后直接管理本机，点「连接服务器」即可用相同的界面管理 SSH 远端。

[下载桌面版](https://github.com/Stephen2974/relay-switch/releases/latest) · [使用与恢复](docs/operations.md) · [模型网关](docs/gateway.md) · [开发与测试](docs/development.md) · [设计说明](docs/design.md)

![Relay Switch 界面示意。主页按 Agent 显示当前模型、配置选择、接管开关和最近切换，右上角可连接服务器。](docs/relay.svg)

## 下载

| 系统 | x64 | ARM64 | 运行条件 |
| --- | --- | --- | --- |
| Windows | [下载 EXE](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-Windows-x64.exe) | [下载 EXE](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-Windows-arm64.exe) | Windows 10+ 和 [WebView2](https://developer.microsoft.com/en-us/microsoft-edge/webview2/)，双击运行 |
| macOS | [Intel](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-macOS-x64.tar.gz) | [Apple 芯片](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-macOS-arm64.tar.gz) | macOS 13+，解压得到 `Relay Switch.app` |
| Linux | [下载归档](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-Linux-x64.tar.gz) | [下载归档](https://github.com/Stephen2974/relay-switch/releases/latest/download/Relay-Linux-arm64.tar.gz) | glibc、图形桌面、会话 D-Bus、GTK 3.24 和 WebKit2GTK 4.1，解压后运行 `./relay-switch` |

Windows x64 已做桌面实测。其他目标完成交叉编译和产物检查，尚未在对应设备上操作界面。发布包未使用开发者证书签名或通过 Apple 公证，系统可能提示或阻止运行。请从本仓库下载，对照 [SHA256SUMS.txt](https://github.com/Stephen2974/relay-switch/releases/latest/download/SHA256SUMS.txt) 核对文件。

**从旧版升级**请先关闭旧进程，备份 `~/.relay-switch/relay.vault` 和重要 Agent 文件。[升级步骤](docs/operations.md#从旧版升级)

## 第一次切换

1. 打开应用，在「Agent」页确认当前工作区是「本机」。如果已有配置，可从对应行的「…」选择「保存当前文件」。首次保存时会设置主密码。
2. 点 Agent 右侧的选择框，选已保存的配置，或「导入配置文件」。也可以先「添加供应商」，再选模型。只有需要协议转换、故障转移或统一入口时才需要网关。
3. 核对文件路径、目标和脱敏预览，点「确认切换」。新开 Agent 会话使用新配置。Relay 管理配置文件，使用前请自行安装相应的 Agent。

后续按 **Ctrl+K** 搜索任意 Agent、配置或方案。macOS 用 **⌘** 代替 Ctrl。已确认且未发生变化的本机自动配置可快速切换，设置中可以关闭。远端切换始终先预览。

| 想做的事 | 操作 |
| --- | --- |
| 同时换一整套开发环境 | 在「方案」保存多个 Agent 的选择，下一次点方案名称 |
| 回到上一次配置 | 在「最近切换」点「撤销」 |
| 退出某个 Agent 的接管 | 关闭该行开关，预览并确认还原接管前的文件。需要完整、连续的备份 |
| 把本机配置用在服务器 | 点「连接服务器」或按 Ctrl+Shift+P。核对 SSH 主机指纹，连接后从同一配置库选择。要复制库外的自定义文件，可先在本机「保存当前文件」 |
| 让 Codex 调用 Chat Completions 模型 | 添加供应商后从 Codex 行选模型，Relay 可通过[网关](docs/gateway.md)转换协议 |
| 上游限流时切换备用供应商 | 在「路由」创建优先级路由组，再从 Agent 行选择该组 |

## 文件与凭据

- 配置库、SSH 登录信息、密钥与切换备份保存在本机加密保险库中。请保管主密码。Windows 可选用当前用户的 DPAPI 自动解锁。
- **直连**会把供应商密钥写进目标 Agent 文件，退出应用后仍能使用。**网关**写入限定路由的密钥，要求 Relay 运行且已解锁。远端使用 SSH 反向隧道，无需额外安装 Relay。
- **自定义文件**按原文替换。导入他人配置前请检查命令、插件、绝对路径和凭据。Codex 登录文件仅在明确选用时纳入配置。自动切换会保留多数非受管字段。[查看文件路径和合并规则](docs/operations.md#文件路径与合并规则)
- 外部编辑、SSH 断线或备份不完整时，Relay 会阻止不安全的恢复。[了解撤销和中断恢复](docs/operations.md#撤销清理和中断恢复)

## 技术与参考

Go + Wails 3.1 + TypeScript / React。桌面界面随程序打包，通过 Wails 绑定调用 Go，无需启动浏览器或管理端口。模型网关默认监听 `127.0.0.1:17431`。

交互参考 [CC Switch](https://github.com/farion1231/cc-switch)、[Magpie](https://usemagpie.ai/docs/zh/start)、[Maggie](https://github.com/marciosete/maggie) 和 [VS Code Remote - SSH](https://code.visualstudio.com/docs/remote/ssh)。[设计说明](docs/design.md)介绍各自的借鉴点。依赖和第三方声明见 [THIRD_PARTY_NOTICES.txt](https://github.com/Stephen2974/relay-switch/releases/latest/download/THIRD_PARTY_NOTICES.txt)。

如需先在隔离目录和临时 SSH 服务器上试用，可按[开发与测试](docs/development.md)运行演示程序。
