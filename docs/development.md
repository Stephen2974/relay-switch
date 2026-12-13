# 开发、测试和打包

[返回首页](../README.md)

需要 Python 3.11+、uv、Node.js 22.12+ 和 npm。发布构建使用 Windows x64、Python 3.14 和 Node.js 24。锁文件为 `uv.lock` 与 `web/package-lock.json`。

## 源码启动

```sh
uv sync --locked
npm --prefix web ci
npm --prefix web run build
uv run python -m relay
```

开发时可以分别运行 `uv run python -m relay --api-only --data-dir .local/dev` 和 `npm --prefix web run dev`。打开 `http://127.0.0.1:5173`。开发代理只为该本地来源转发管理请求，后端默认端口为 17430。开发环境通过 `python -m relay` 启动，安装 wheel 后另有 `relay-switch` 命令。

| 文件 | 职责 |
| --- | --- |
| `relay/cli.py`、`api.py` | 两个独立的回环监听器、启动互斥、会话和浏览器来源验证 |
| `relay/catalog.py`、`profiles.py` | 数据校验、依赖保护、配置渲染与脱敏 |
| `relay/service.py`、`vault.py` | 预览、部署、恢复日志、回滚链和加密持久化 |
| `relay/remote.py` | 指纹固定、SSH 身份认证、SFTP 暂存与反向隧道 |
| `relay/gateway.py`、`bridge*.py` | 密钥范围、路由、流式事件、工具调用和上游统计 |
| `web/src` | React 控制台、配置编辑器和交互测试 |

## 自动化验证

```sh
uv run python -m pytest -q
uv run ruff check relay scripts tests launcher.py
uv run ruff format --check relay scripts tests launcher.py
npm --prefix web test
npm --prefix web run build
uv run tests/gateway_sdk_check.py
```

测试用的 SSH 服务器仅监听本机临时端口，Windows 上通过 SFTP 测试适配器模拟 POSIX 权限位。默认测试不会使用个人配置或真实模型账号。SDK 检查脚本会单独安装测试依赖，以真实 OpenAI 和 Anthropic SDK 解析模拟上游的 JSON 和 SSE。

本机安装原生 Codex 或 Claude Code 可执行程序后，可以在隔离的临时主目录中验证实际客户端。两个参数可任选一个。路径需为可执行程序绝对路径。

```sh
uv run python -m tests.gateway_cli_check --codex /absolute/path/to/codex --claude /absolute/path/to/claude
```

## 构建发布产物

先执行源码启动章节中的依赖安装和前端构建。wheel 中包含 `web/dist`，Windows 单文件程序还内置 Python 运行时。第三方声明生成脚本读取构建环境中的许可证文件和依赖清单，建议使用官方 CPython Windows x64 安装构建 Windows 版本。

```sh
uv build --wheel
uv run python -m scripts.notices
uv run python -m scripts.build_windows
```

使用独立空目录运行待验收的包，不要指向日常保险库。在另一个终端运行验收脚本。它会初始化一次性保险库，验证静态资源、SSH 指纹、部署、反向隧道、503 切换、流式协议转换、回滚与锁定。每轮请选择新的空目录。

```powershell
.\dist\Relay-Windows-x64.exe --no-browser --port 18730 --gateway-port 18731 --data-dir .local/release-check
```

```sh
uv run python -m tests.release_smoke --port 18730
```

测试 wheel 时在新虚拟环境中安装该文件，从源码目录之外启动 `relay-switch`，使用另一对端口并重复上述验收。停止测试进程后再制作发布附件，使用 SHA-256 校验每个附件。
