## Relay Switch 桌面版

打开窗口即可切换本机的 **Claude Code、Codex、Gemini CLI 和 OpenCode**。点右上角「连接服务器」后，同一个选择框用于远端配置。点「返回本机」结束管理连接。

![Relay Switch 桌面界面示意](https://raw.githubusercontent.com/Stephen2974/relay-switch/v0.3.0/docs/relay.svg)

### 下载与运行

| 系统 | x64 | ARM64 |
| --- | --- | --- |
| Windows 10+ | [下载 EXE](https://github.com/Stephen2974/relay-switch/releases/download/v0.3.0/Relay-Windows-x64.exe) | [下载 EXE](https://github.com/Stephen2974/relay-switch/releases/download/v0.3.0/Relay-Windows-arm64.exe) |
| macOS 13+ | [Intel](https://github.com/Stephen2974/relay-switch/releases/download/v0.3.0/Relay-macOS-x64.tar.gz) | [Apple 芯片](https://github.com/Stephen2974/relay-switch/releases/download/v0.3.0/Relay-macOS-arm64.tar.gz) |
| Linux | [下载归档](https://github.com/Stephen2974/relay-switch/releases/download/v0.3.0/Relay-Linux-x64.tar.gz) | [下载归档](https://github.com/Stephen2974/relay-switch/releases/download/v0.3.0/Relay-Linux-arm64.tar.gz) |

Windows 需要 WebView2 Runtime，双击 EXE 启动。macOS 解压后打开 `Relay Switch.app`。Linux 预编译包适用于使用 glibc 的桌面发行版，需会话 D-Bus、GTK 3.24 与 WebKit2GTK 4.1，解压后运行 `./relay-switch`。托盘支持取决于桌面环境。发布包内嵌界面，无需安装 Go 或 Node.js。

Windows x64 已做桌面实测，其余五个构建目标已做交叉编译和产物检查。程序未使用开发者证书签名，macOS 包未公证。系统可能提示或阻止运行。下载后请对照附件 `SHA256SUMS.txt` 校验。

### 这版可以做什么

- 点 Agent 行选择已有配置、导入文件、选择供应商模型或路由组。可先「保存当前文件」再切换。
- 按 **Ctrl+K** 搜索并切换，按 **Ctrl+Shift+P** 选择服务器，macOS 使用 ⌘。支持深浅色外观和系统托盘。
- 用「方案」一起切换多个 Agent。自动备份后可撤销。关闭某行的接管开关，可以预览并还原该 Agent 本轮接管前的文件。需要完整连续的备份。
- SSH 管理连接保持在线，断线后停止对该主机的操作。远端切换始终需要预览确认。
- 网关支持优先级故障转移、轮询、流式输出、用量统计和常用协议转换。远端网关通过 SSH 反向隧道调用本机。网关需要应用运行并保持解锁。

### 从旧版升级

请先处理未完成的切换、退出旧进程，备份 `~/.relay-switch/relay.vault` 和重要 Agent 文件。用原主密码解锁桌面版。曾经指定过数据目录或网关端口的用户请继续使用 `--data-dir` 和 `--gateway-port`。网页管理端、`--port` 和 `--no-browser` 已移除。

直连模式会将供应商密钥写入目标配置。自定义导入会完整替换所选文件。请核对工作区和脱敏预览，确认后新开 Agent 会话。

[使用与恢复](https://github.com/Stephen2974/relay-switch/blob/v0.3.0/docs/operations.md) · [模型网关](https://github.com/Stephen2974/relay-switch/blob/v0.3.0/docs/gateway.md) · [开发和测试](https://github.com/Stephen2974/relay-switch/blob/v0.3.0/docs/development.md)
