## Relay Switch 0.1.0

用一份配置管理多台远程开发机。通过 SSH 选择服务器，导入自己的配置或从供应商和路由组生成设置，预览后部署，支持回滚。

### 下载

- **Windows x64** 直接运行 `Relay-Windows-x64.exe`，无需预装 Python 或 Node.js。当前版本未签名。
- **跨平台** 在 Python 3.11+ 虚拟环境中运行 `python -m pip install ./relay_switch-0.1.0-py3-none-any.whl`，然后执行 `relay-switch`。首次安装需要下载依赖。
- `SHA256SUMS.txt` 提供文件校验值，`THIRD_PARTY_NOTICES.txt` 收录第三方声明。

浏览器默认打开 `http://127.0.0.1:17430`。请设置并妥善保管主密码。首次连接请通过独立渠道核对 SSH 指纹。

### 功能

- Claude Code、Codex、OpenCode、Gemini CLI。支持私钥、SSH Agent 和密码认证。
- SFTP 写入、加密备份、冲突检测、逐步回滚和中断恢复。
- 网关支持单路由密钥、SSH 反向隧道、优先级故障转移、轮询、冷却与用量统计。
- Responses、Chat Completions 和 Messages 支持常用请求、SSE 与函数调用转换。Gemini 仅支持原生协议。

### 已验证的范围

Windows 上在 Python 3.11 与 3.14 分别运行 114 项后端测试，另有 7 项前端测试。两份安装包均通过本机隔离 SSH/SFTP、反向隧道、模拟 503 切换及回滚验收。使用 Codex 0.177.3 和 Claude Code 2.1.322 连接过模拟上游。没有使用真实计费接口，未在 macOS 或 Linux 主机上实机验收。

### 使用限制

目标服务器需已有 Agent 和兼容 POSIX 的 SSH/SFTP 服务。网关模式需保持本机进程运行、保险库解锁、隧道在线。直连会把密钥写入远端。自定义模式会完整替换对应文件。请阅读[操作与恢复](https://github.com/Stephen2974/relay-switch/blob/v0.1.0/docs/operations.md)和[网关说明](https://github.com/Stephen2974/relay-switch/blob/v0.1.0/docs/gateway.md)。
