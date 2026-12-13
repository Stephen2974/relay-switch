# 模型网关

[返回首页](../README.md)

要让远端 Codex 通过本机 Ollama 工作，可以在「供应商」选择 Ollama 预设，在「路由组」新建 `coding` 并选择已安装的模型。新建 Codex 配置，选择「网关路由」和 `coding`，再预览并部署。部署后，Codex 通过 SSH 反向隧道访问本机 Relay。**请保持 Relay 运行、保险库解锁、隧道在线。**

## 供应商预设

「添加供应商」可以选择以下预设，也可以选「自定义」。预设填入的协议和地址都能修改。切换预设会清空之前输入的密钥，Ollama 会填入占位值 `ollama`。

| 预设 | 默认协议 | API 基础地址 |
| --- | --- | --- |
| OpenAI | OpenAI Responses | `https://api.openai.com/v1` |
| Anthropic | Anthropic Messages | `https://api.anthropic.com` |
| Gemini | Gemini | `https://generativelanguage.googleapis.com` |
| DeepSeek | OpenAI Chat Completions | `https://api.deepseek.com/v1` |
| Ollama | OpenAI Chat Completions | `http://127.0.0.1:11434/v1` |

从需要 Chat Completions 的直连配置中添加 OpenAI 时，预设会选用 Chat Completions。一个供应商记录绑定一种协议。同一服务要同时作为 Responses 和 Chat Completions 上游时，可分别添加两条记录。

填写基础地址时请省略请求端点、账号、查询参数和片段。修改基础地址需要重新输入密钥。远程端点要求 HTTPS，`localhost`、`127.0.0.1` 和 `[::1]` 可用 HTTP。OpenAI 兼容服务的裸域名会自动补 `/v1`，自带路径时直接在该路径下拼接接口名。Anthropic 自动补缺失的 `/v1`，Gemini 默认补 `/v1beta`，并保留显式填写的 `/v1`、`/v1beta` 或 `/v1alpha`。

**留意回环地址指向哪台电脑。** 模型发现和网关转发都由运行 Relay 的电脑发起。直连时由远端 Agent 发起，`127.0.0.1` 指向远端服务器。要直连服务器上的 Ollama，可手动输入那台服务器已安装的模型 ID。

## 获取上游模型 ID

在直连配置或路由组目标中选定已保存的供应商，点击「获取模型」或「刷新模型」。选中列表项后仍可手动修改。切换供应商或编辑草稿不会自动发起查询。

| 供应商协议 | 本机发起的发现请求，以默认基础地址为例 |
| --- | --- |
| OpenAI Responses、Chat Completions | `GET /v1/models` |
| Anthropic Messages | `GET /v1/models?limit=1000` |
| Gemini | `GET /v1beta/models?pageSize=1000` |

Relay 使用该供应商的 API Key 查询一次，超时 12 秒，最多读取 4 MiB，去重并保留至多 1,000 个有效 ID。不会继续翻页。如果接口不可用、列表不完整或返回空列表，可直接输入模型 ID。Gemini 路由请填写短名称，省略 `models/` 前缀。模型出现在列表里并不保证该账号有推理权限或支持指定接口。

## 路由组与密钥

每个路由组有一个模型别名和 1–32 个目标，每个目标指定供应商与模型 ID。别名长 1–64 个字符，支持英文字母、数字、点、下划线和短横线。调用时区分大小写。Gemini 需要独立路由组。

- **优先级故障转移** 从列表第一项开始，依次尝试兼容且未冷却的目标。
- **轮询** 每次移动起点，同样跳过冷却目标。不同路由组、客户端协议和操作各自轮询。
- **保存路由修改** 后，新请求立即使用新目标。发生故障转移时，同一请求的内容可能发给多个供应商。请按数据敏感程度分组，并在供应商侧设置预算。

网关部署会自动签发仅能使用该路由组的密钥。重新部署会替换之前的自动密钥，回滚则恢复先前部署的密钥和路由引用。如果旧密钥已泄漏，请重新部署，避免回滚到泄漏的版本。

接入其他本机应用时，在「本地网关」创建密钥。**密钥只显示一次**。选择一个路由组后，调用方传入其他 `model` 也无法切换到别的组。确需按请求切换时，可授权「全部路由组」，此授权包括未来新增的组。此时传入别名，例如 `coding` 或 `group/coding`。撤销密钥会阻止新调用。

## 客户端接口

本机网关默认监听 `http://127.0.0.1:17431`。如启动时设置了 `-gateway-port`，请使用「本地网关」页面显示的端口。远端 Agent 使用该服务器设置的反向隧道端口。

| 客户端 | SDK 基础地址 | 推荐认证头 |
| --- | --- | --- |
| OpenAI | `http://127.0.0.1:17431/v1` | `Authorization: Bearer …` |
| Anthropic | `http://127.0.0.1:17431` | `x-api-key` 或 Bearer |
| Gemini | `http://127.0.0.1:17431` | `x-goog-api-key` |

客户端使用网关密钥。Relay 转发时改用供应商密钥，不转交客户端的认证头和 Cookie。发现请求与推理请求均不跟随重定向、不继承系统代理。

| 网关端点 | 同协议上游 | 可转换的上游 |
| --- | --- | --- |
| `POST /v1/responses` | JSON、SSE | Chat Completions、Messages |
| `POST /v1/chat/completions` | JSON、SSE | Responses、Messages |
| `POST /v1/messages` | JSON、SSE | Responses、Chat Completions |
| `POST /v1/responses/compact`、`POST /v1/responses/input_tokens` | Responses | 仅原生 |
| `POST /v1/messages/count_tokens` | Messages | 仅原生 |
| `POST /v1beta/models/{model}:generateContent`、`:streamGenerateContent`、`:countTokens` | Gemini，路径前缀也可用 `/v1/models/` | 仅原生 |

`GET /v1/models` 只列出当前密钥可访问的非 Gemini 路由别名，`GET /v1beta/models` 列出 Gemini 路由别名。两者都从本地配置读取，不会向供应商请求模型列表。

### 用 Node.js 调用

将网关密钥放入当前进程的 `RELAY_KEY` 环境变量，保存下列 TypeScript 为 `relay-check.mts`。在 [Node.js 24](https://nodejs.org/api/typescript.html) 中运行 `node relay-check.mts` 可查看路由列表。确认有 `coding` 路由后，加上 `--generate` 发送一次推理请求，**可能产生费用**。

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

## 故障转移与计量

上游连接与 TLS 握手的超时分别为 10 秒。网关等待上游响应头的上限为 180 秒，每次读到响应数据会重置 180 秒的空闲计时器。客户端上传请求体的读取时限为 2 分钟，请求体上限 32 MiB。每次尝试最多读取 64 MiB 上游响应，流式响应按整条流累计。

| 失败情形 | 默认冷却 |
| --- | --- |
| 网络错误、超时、响应无法解析或流式响应中断 | 5 秒 |
| 3xx 重定向、5xx | 10 秒 |
| 401、402、403、404、408、409、429 | 30 秒 |
| 其他 4xx，例如参数错误 400 | 不冷却，直接返回错误 |

冷却由相同的供应商记录和模型 ID 共享。可重试的 4xx、5xx 带有有效 `Retry-After` 时，优先使用其中的秒数或 HTTP 日期，限制在 1–300 秒之间。所有兼容目标都在冷却时，网关返回 503 和 `Retry-After`。**一旦向客户端发出首个流式事件，就不会重放请求**，以免重复生成内容或重复调用工具。

「本地网关」展示本次解锁以来的请求数、最终失败数、进行中请求数、上游报告的 Token 用量以及最近 100 条上游尝试。一次请求可能对应多条尝试。用量统计依赖上游实际返回的字段，费用以供应商账单为准。锁定会中断转发，并清空统计、冷却和会话关联。

## 协议边界

跨协议转换支持常见文本、图片输入、函数调用和工具结果。文本可增量输出，转换后的工具参数会先组装完整，再交给客户端执行。需要托管工具、专属推理块、缓存、计数或压缩等能力时，请选择对应的原生协议。网关不支持 WebSocket、厂商订阅登录、OAuth 代管或 Gemini 跨协议转换。

原生 Responses 的 `previous_response_id` 会关联原网关密钥、供应商账号和模型，避免续接请求被轮询或故障转移到另一账号。网关只在内存保留最近 1,024 个关联的摘要。如果没有记录且路由内只有一个原生 Responses 目标，会使用该目标。多个目标无法确定归属或已记录的账号发生变化时返回 409，请发送完整历史或重新开始会话。

协议细节可查阅 [OpenAI Responses](https://developers.openai.com/api/reference/resources/responses/streaming-events)、[Anthropic 流式事件](https://platform.claude.com/docs/en/build-with-claude/streaming) 和 [Gemini API](https://ai.google.dev/api/generate-content)。
