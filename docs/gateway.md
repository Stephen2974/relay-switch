# 本机模型网关

[返回首页](../README.md) · [切换配置、SSH 与恢复](operations.md)

想让 Codex 调用只提供 Chat Completions 的模型，或在主模型限流时自动改用备用账号，可以让 Agent 连接 Relay 的本机网关。Agent 文件里写入限定路由的密钥。每次请求由运行 Relay 的电脑选择上游，再用供应商的 API 密钥发出。

**使用网关期间，请保持桌面应用运行、保险库解锁。** 直连供应商时，Agent 自己请求上游，退出 Relay 后仍可继续使用。

## 第一次使用

以 Codex 调用本机 Ollama 为例。先启动 Ollama，确认已装好要用的模型。

1. 在「供应商」点「添加供应商」，选择「Ollama」。检查地址和密钥，点「保存供应商」。
2. 在「Agent」确认左上方是「本机」。点 Codex 行的配置选择框，在「从供应商选模型」下选 Ollama，点「获取模型」或输入完整模型 ID。
3. Ollama 预设使用 Chat Completions，Codex 使用 Responses，Relay 会自动选择协议转换。若上下游协议相同，勾选「使用本机网关」即可。点「预览并切换」，核对目标和文件后点「确认切换」。Relay 会保存可复用配置，按需创建单模型路由组。
4. 新开 Codex 会话，发送一条简短请求。在「网关」的「上游请求」查看实际供应商、模型、状态和耗时。

想让**远端**也用这份配置，在「Agent」点「连接服务器」，按[连接步骤](operations.md#用-ssh-切换远端配置)进入远端工作区，再从 Codex 的「已保存配置」里选刚才那一份。确认后，远端访问自己的回环端口，请求经 SSH 反向隧道传回本机。两个工作区各用一把密钥。

## 添加主备线路

1. 在「供应商」分别保存主、备服务。即使使用同一基础地址，不同账号也请分开添加。
2. 点「路由」→「创建路由组」。填入模型别名，例如 `coding`。别名长 1–64 个字符，可用英文字母、数字、点、下划线和短横线。调用时须与保存的大小写一致。不能创建仅大小写不同的两个别名。
3. 每个目标选择一条供应商记录和一个实际模型 ID。点「添加目标」添加备选项，拖动或用上下箭头排序。每组 1–32 个目标。Gemini 目标必须单独成组。
4. 选择「优先级故障转移」或「轮询」，点「保存路由组」。回到「Agent」，在目标 Agent 的配置选择框内选「路由组」下的 `coding`。也可以在「配置库」新建「网关路由」配置，指定路由组和 Agent 设置。

优先级模式从第一项开始，轮询模式每次移动起点。两者都会跳过不兼容或正在冷却的目标。轮询位置按路由组、客户端协议和操作分别计算。**故障转移可能把同一份对话、代码和工具结果交给多个供应商，也可能产生多次费用。** 仅将允许接收这些内容的服务放进同一组。

调整目标、顺序、策略或供应商密钥后，网关收到的新请求立即使用新设置。更换账号或协议后建议新开会话。Agent 文件中的设置需按下表同步。

| 哪些设置变了 | 需要做什么 |
| --- | --- |
| 直连供应商地址或密钥 | 在使用该配置的每个工作区重新应用，更新文件里的地址或密钥 |
| 网关路由别名 | 更新按模型名调用的应用，重新应用 Claude Code、Codex 或 OpenCode 的相关网关配置 |
| Gemini 网关的首个目标模型 | 重新应用 Gemini 配置。Gemini CLI 文件里使用首个目标的模型名，只改别名时无需重写 |

## 供应商与模型列表

以下是「添加供应商」里的起始值，可按实际服务修改。若供应商只实现某一种协议，请选对应项。同一地址要同时作为 Responses 和 Chat Completions 上游，可分别保存两条记录。

| 预设 | 默认 API 协议 | API 基础地址 |
| --- | --- | --- |
| OpenAI | OpenAI Responses | `https://api.openai.com/v1` |
| Anthropic | Anthropic Messages | `https://api.anthropic.com` |
| Gemini | Gemini | `https://generativelanguage.googleapis.com` |
| DeepSeek | OpenAI Chat Completions | `https://api.deepseek.com/v1` |
| Qwen | OpenAI Chat Completions | `https://dashscope.aliyuncs.com/compatible-mode/v1` |
| Mistral | OpenAI Chat Completions | `https://api.mistral.ai/v1` |
| Groq | OpenAI Chat Completions | `https://api.groq.com/openai/v1` |
| xAI | OpenAI Responses | `https://api.x.ai/v1` |
| OpenRouter | OpenAI Chat Completions | `https://openrouter.ai/api/v1` |
| Ollama | OpenAI Chat Completions | `http://127.0.0.1:11434/v1` |
| LM Studio | OpenAI Responses | `http://127.0.0.1:1234/v1` |

- 其他服务选「自定义」。从 OpenCode 直连入口添加 OpenAI 或 LM Studio 时，默认选 Chat Completions。Qwen 预设使用北京地域，请核对密钥所属地域。
- 切换预设会清空原密钥。Ollama、LM Studio 分别填入占位值 `ollama`、`lm-studio`，启用了认证时请替换。编辑已保存的基础地址后须重新输入密钥。
- 只填基础地址，省略具体请求端点、账号、查询参数和片段。远程地址要求 HTTPS，`localhost`、`127.0.0.1` 和 `[::1]` 可用 HTTP。OpenAI 兼容服务的裸域名会补 `/v1`，自带路径时直接拼接端点。Anthropic 自动补缺失的 `/v1`。Gemini 默认补 `/v1beta`，保留显式的 `/v1`、`/v1beta` 或 `/v1alpha`。
- Gemini CLI 单独处理 API 版本。自动配置时，直连地址末尾的 `/v1` 或 `/v1alpha` 会移至 `.env` 的 `GOOGLE_GENAI_API_VERSION`。根地址、`/v1beta` 和网关模式清除旧版本变量，由客户端使用默认的 `v1beta`。自定义文件将保留原文。
- **模型发现和网关转发始终从本机发起。** 远端直连时 `127.0.0.1` 指远端服务器。若服务只能从远端访问，请手动填写远端可用的模型 ID。

「获取模型」或「刷新模型」会用所选供应商的密钥请求一次模型列表。在路由目标行，点击模型输入框旁的列表图标。只选择供应商或输入模型名不会触发请求。

| 协议 | 以默认路径为例 |
| --- | --- |
| OpenAI Responses、Chat Completions | `GET /v1/models` |
| Anthropic Messages | `GET /v1/models?limit=1000` |
| Gemini | `GET /v1beta/models?pageSize=1000` |

查询超时 12 秒，最多读取 4 MiB，去重后保留至多 1,000 个有效 ID，不继续翻页。查询失败、模型未列出或服务不提供列表时，可手动输入。Gemini 路由用短名称，省略 `models/`。列出模型并不保证该账号有推理权限。

## 网关和隧道何时可用

| 操作 | 结果 |
| --- | --- |
| 本机切换到网关 | Agent 访问本机 `127.0.0.1:17431`，实际端口以「网关」→「本机地址」为准。 |
| 远端切换到网关 | 先建立反向隧道，再写配置。同一台服务器记录下的 Agent 共用一条隧道。 |
| 返回本机、切换服务器或管理连接断开 | 已启用的反向隧道独立运行。到「网关」→「SSH 反向隧道」查看状态或手动开启、关闭。关闭隧道会影响这台服务器上所有依赖它的 Agent。 |
| 远端最后一个网关配置切换到直连或自定义 | 这台服务器不再有受管网关密钥时，Relay 会关闭对应隧道。 |
| 锁定保险库 | 中断转发，关闭 SSH 管理连接和隧道，清空统计、冷却和会话关联。网关监听端口仍在，已锁定时返回 503。 |
| 退出应用或重新解锁 | 退出会停止网关。下次解锁后，网关可用时会尝试恢复已启用的隧道。远端文件管理需重新连接。 |

已建立的隧道遇到网络中断会尝试重连，等待时间从 1 秒逐步增加到 30 秒。首次建立失败或认证失败时，先检查 SSH 凭据、指纹、转发权限和端口，再点「关闭隧道」→「开启隧道」。每条隧道最多同时转发 128 个连接。

**端口被占用时先暂停使用指向该端口的 Agent**，以免把请求和密钥发给其他程序。释放本机端口后点提示中的「重试」，也可以退出后用 `--gateway-port 17531` 重启。改端口后，本机 Agent 原网关密钥在新端口停用，请到「配置库」点「重新应用」。恢复指向旧端口的备份需用原端口启动。远端 Agent 使用各自独立的远端回环端口。

## 让其他应用调用网关

在「网关」点「创建网关密钥」，填入名称并选择路由权限，点「创建密钥」。**密钥仅显示一次。** 复制保存后点「我已保存」。可在「网关密钥」列表撤销，撤销后无法再用它发起新请求。

- 只选一个路由组时，调用方即使改了 `model`，仍使用这一个组。
- 「全部路由组」允许访问当前和将来的全部组。请求中要指定模型别名，例如 `coding` 或 `group/coding`。
- 通过 Agent 切换自动生成的密钥只授权一个路由组，不列入手动创建的密钥列表。再次切换会替换旧密钥，撤销切换可能重新启用旧密钥。如果旧密钥泄漏，请重新应用配置，避免恢复含泄漏密钥的备份。

| 客户端 | 默认 SDK 基础地址 | 推荐认证头 |
| --- | --- | --- |
| OpenAI | `http://127.0.0.1:17431/v1` | `Authorization: Bearer …` |
| Anthropic | `http://127.0.0.1:17431` | `x-api-key` 或 Bearer |
| Gemini | `http://127.0.0.1:17431` | `x-goog-api-key` |

客户端只填网关密钥。Relay 重新构造上游认证头，不转交客户端凭据和 Cookie。模型发现和网关转发都不跟随重定向，不继承系统代理。网关只监听 IPv4 回环地址，不要公开转发端口。

### 用 Node.js 调用

将网关密钥放入当前进程的 `RELAY_KEY` 环境变量，保存下列 TypeScript 为 `relay-check.mts`。若修改过端口，请同步修改 `base`。用 [Node.js 24](https://nodejs.org/api/typescript.html) 运行 `node relay-check.mts` 可查看路由列表。确认有 `coding` 路由后，加上 `--generate` 发送一次推理请求，**可能产生费用**。

```ts
const key = process.env.RELAY_KEY
if (!key) throw new Error('请设置 RELAY_KEY')

const base = 'http://127.0.0.1:17431/v1'
const headers = { Authorization: 'Bearer ' + key, 'Content-Type': 'application/json' }

async function call(path: string, body?: object) {
  const response = await fetch(base + path, {
    method: body ? 'POST' : 'GET',
    headers,
    redirect: 'error',
    body: body ? JSON.stringify(body) : undefined,
  })
  if (!response.ok) throw new Error('HTTP ' + response.status + ' ' + await response.text())
  return response.json()
}

const models = await call('/models') as { data: { id: string }[] }
console.log(models.data.map(model => model.id))

if (process.argv.includes('--generate')) {
  if (!models.data.some(model => model.id === 'coding')) {
    throw new Error('当前密钥未列出 coding 路由')
  }
  console.log(await call('/responses', { model: 'coding', input: 'Reply with OK.' }))
}
```

## 协议兼容范围

| 网关端点 | 同协议上游 | 可转换的上游 |
| --- | --- | --- |
| `POST /v1/responses` | JSON、SSE | Chat Completions、Messages |
| `POST /v1/chat/completions` | JSON、SSE | Responses、Messages |
| `POST /v1/messages` | JSON、SSE | Responses、Chat Completions |
| `POST /v1/responses/compact`、`POST /v1/responses/input_tokens` | Responses | 仅原生 |
| `POST /v1/messages/count_tokens` | Messages | 仅原生 |
| `POST /v1beta/models/{model}:generateContent`、`:streamGenerateContent`、`:countTokens` | Gemini，路径前缀也可用 `/v1/models/` | 仅原生 |

`GET /v1/models` 列出当前密钥可访问的非 Gemini 路由别名，`GET /v1beta/models` 列出 Gemini 路由别名。两者都从本地配置读取，不请求供应商的模型列表。

跨协议转换支持常见文本、图片输入、函数调用和工具结果。文本可增量输出，转换后的工具参数会先组装完整，再交给客户端执行。需要托管工具、专属推理块、缓存、计数或压缩等能力时，请选择对应的原生协议。网关不支持 WebSocket、厂商订阅登录、OAuth 代管或 Gemini 跨协议转换。

原生 Responses 的 `previous_response_id` 会关联原网关密钥、供应商账号和模型，避免续接请求被轮询或故障转移到另一账号。网关只在内存保留最近 1,024 个关联的摘要。如果没有记录且路由内只有一个原生 Responses 目标，会使用该目标。多个目标无法确定归属或已记录的账号发生变化时返回 409，请发送完整历史或重新开始会话。

协议细节可查阅 [OpenAI Responses](https://developers.openai.com/api/reference/resources/responses/streaming-events)、[Anthropic 流式事件](https://platform.claude.com/docs/en/build-with-claude/streaming) 和 [Gemini API](https://ai.google.dev/api/generate-content)。

## 排查失败与用量

查看「网关」→「上游请求」。这里按时间倒序展示最近 100 次上游尝试的元数据。一次网关请求可能尝试多条线路，全部失败才计为一次失败。输入、输出 Token 取决于上游实际返回的用量字段。费用以供应商账单为准。

「路由」会显示目标的冷却时间。同一条供应商记录与同一模型 ID 的组合在不同路由间共享冷却。**网关已向客户端发出流式事件后，不再重放请求。**

| 上游失败情形 | 默认冷却 |
| --- | --- |
| 网络错误、超时、响应无法解析或流式响应中断 | 5 秒 |
| 3xx 重定向、5xx | 10 秒 |
| 401、402、403、404、408、409、429 | 30 秒 |
| 其他 4xx，例如参数错误 400 | 不冷却，直接返回错误 |

可重试的 4xx、5xx 带有效 `Retry-After` 时优先使用其中的秒数或 HTTP 日期，限制在 1–300 秒。所有兼容目标都在冷却时返回 503 和 `Retry-After`。若「上游请求」里没有对应记录，先检查保险库、客户端地址和网关密钥。若记录中某供应商返回 401，检查该供应商的 API 密钥。

客户端请求体上限 32 MiB，读取时限 2 分钟。每次上游尝试最多读取 64 MiB，流式响应按整条流累计。上游连接与 TLS 握手超时各 10 秒，等待响应头最多 180 秒，每次读到响应数据都会重置 180 秒的空闲计时器。
