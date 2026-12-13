# 桌面交互与配置切换

[回到首页](../README.md) · [操作手册](operations.md) · [协议与网关](gateway.md) · [构建与验证](development.md)

## 先选 Agent，再选要用的配置

Relay 每次打开都回到本机。主页的每一行对应一个 Agent。左侧展示从实际文件读到的状态，右侧用于选择配置、模型或路由组。开关表示当前工作区中该 Agent 是否已有 Relay 管理的切换记录。Agent 运行状态、账户余额和模型权限需要在客户端或供应商侧确认。

配置库、供应商、方案和路由组由所有工作区共用。文件内容、当前选择、变更记录与撤销链归属具体工作区。窗口同时只管理一个目标，下方状态栏持续显示目标。单独启动的网关隧道可以继续为其他主机转发请求。

| 设计参考 | Relay 中的处理 |
| --- | --- |
| [CC Switch](https://github.com/farion1231/cc-switch) | 按 Agent 管理配置，允许复用供应商并保留各自的文件格式。可单独导入自定义文件。 |
| [Magpie 的 Agent 选模型流程](https://usemagpie.ai/docs/zh/start) | 同一页并列各个 Agent、下拉选择和接管开关。通过方案保存多个 Agent 的组合。 |
| [Maggie](https://github.com/marciosete/maggie) | 紧凑的桌面布局、深色外观和可随时查看当前上下文的状态栏。 |
| [VS Code Remote - SSH](https://code.visualstudio.com/docs/remote/ssh) | 选择主机后保留原有操作习惯。Relay 只使用 SSH / SFTP 和可选的反向转发，远端无需安装管理程序。 |
| [LiteLLM 路由策略](https://docs.litellm.ai/docs/routing) | 将优先级、轮询、临时故障冷却与已开始的流式输出分开处理。 |

以上项目用于设计参考。各模块独立实现，兼容范围以本项目的实现和测试为准。

## 窗口和 Go 服务

- `main.go` 通过 Wails 创建窗口、托盘与本机单实例。React / TypeScript 界面由 Go 内嵌，系统 WebView 在应用内渲染。`web/src/native.ts` 封装桌面调用，管理操作通过 `Desktop.Request` 进入 `internal/control`。
- 只有可选的模型推理服务使用回环 TCP 端口。它没有保险库、文件管理或 SSH 的 HTTP 接口。端口冲突时仍可使用直连与自定义文件。
- 连接、指纹读取与获取模型均支持取消。慢速请求不会阻塞已经发布给推理服务的路由快照。窗口发出的配置变更串行执行，收到成功回执后如果刷新失败，界面只重试读取状态。
- 已有保险库在锁定时不提供配置摘要。保存的凭据、原始文件、完整撤销数据不随日常状态返回。编辑已保存的原文和创建一次性显示的网关密钥有单独的显式操作。

## 切换时发生了什么

```mermaid
sequenceDiagram
    participant UI as 桌面窗口
    participant C as Go 配置服务
    participant F as 本机文件或 SSH 工作区
    participant V as 本机加密保险库
    UI->>C: 工作区 ID 和所选配置、模型或方案
    C->>F: 读取需要变更的固定路径
    C-->>UI: 脱敏预览、风险提示和一次性标识
    UI->>C: 提交该标识
    C->>F: 复核同一工作区及原文件
    opt 远端使用网关
        C->>F: 验证或建立反向隧道
    end
    C->>V: 保存待处理记录和原始内容
    C->>F: 暂存、替换、读回核对
    alt 全部验证通过
        C->>V: 提交切换记录及密钥绑定
        C-->>UI: 返回成功并刷新状态
    else 写入后状态无法确定
        C-->>UI: 保留加密记录并引导恢复
    end
```

**预览与确认**　预览标识绑定工作区，五分钟内有效。提交时先消费标识，再执行校验。更改目录中的配置、切换工作区或锁定保险库会使旧计划失效。只有此前确认过且内容相同的本机单项自动配置，在原文件仍与上一份结果一致时才可快速切换。远端、文件覆盖、方案和退出接管必须经过预览。预览是经过脱敏和格式化的结构摘要，不能作为原始备份。

**写入与恢复**　本机仅允许六个相对路径。Windows 在当前用户下创建私有文件，Unix 使用私有权限。远端在核验 SSH 主机指纹的连接中进行 SFTP 文件操作。多文件方案共享一份中断记录。每个文件分步替换，多文件之间存在短暂的中间状态。恢复只在文件仍然等于计划的原文或预期结果时执行，遇到其他内容会保留现场。

**撤销与退出接管**　撤销只退回上一次切换，也可以整批撤销仍完整生效的方案。退出接管按文件逆向核验该 Agent 的连续备份，直到最初的非托管状态。中间未触及的文件按各自最后一次写入核对。当前文件被修改、凭据与记录不符或清理过所需的历史时，自动恢复会停止。

**连接与密钥**　切换主机只替换文件管理连接。SSH 断开会把当前目标留在离线状态，用户需选择重连或返回本机。网关模式按工作区和 Agent 签发限定路由的密钥。切换成功后撤销旧绑定，正常撤销时按备份恢复。网关的重试、冷却及协议转换限制见[网关手册](gateway.md)。

## 配置格式参考

- [Claude Code 的模型选择](https://code.claude.com/docs/en/model-config)与[网关设置](https://code.claude.com/docs/en/llm-gateway)
- [Codex 的配置参考](https://developers.openai.com/codex/config-reference/)
- [Gemini CLI 的配置说明](https://geminicli.com/docs/reference/configuration/)
- [OpenCode 的供应商配置](https://opencode.ai/docs/providers/)

Relay 处理每个 Agent 的默认用户级配置。命令行参数、项目级文件、组织策略、登录状态或终端环境变量仍可能影响生效结果。
