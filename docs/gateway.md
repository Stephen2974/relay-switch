# 模型网关

[返回首页](../README.md)

## 选择上游

「供应商」保存一个 API 基础地址、一种上游协议和一个 API Key。同一服务同时提供 Responses 和 Chat Completions 时，按实际需要分别添加。建议给共享账号设置供应商侧预算，并按数据敏感程度分组，故障转移可能把同一请求发送给组内的多个供应商。

| 上游类型 | 基础地址示例 | Relay 使用的接口 |
| --- | --- | --- |
| OpenAI Responses | `https://api.openai.com/v1` | `POST /v1/responses` |
| Chat Completions | `https://api.openai.com/v1` | `POST /v1/chat/completions` |
| Anthropic Messages | `https://api.anthropic.com` | `POST /v1/messages` |
| Gemini | `https://generativelanguage.googleapis.com` | `POST /v1beta/models/{model}:generateContent` 等 |

地址不包含完整请求端点、账号、查询参数和片段。远程端点要求 HTTPS，本机回环地址可用 HTTP。OpenAI 兼容服务的裸域名会自动补 `/v1`，自带路径则按填写的根路径拼接。Anthropic 端点自动补缺失的 `/v1`，Gemini 默认使用 `/v1beta`。上游请求不跟随重定向，不继承系统代理，不转交客户端的认证和 Cookie。

## 路由组如何工作

- 每个目标由供应商和模型 ID 组成，最多 32 个。别名区分大小写。别名输入框允许英文字母、数字、点、下划线和连字符。
- **优先级** 从第一项开始，跳过冷却中的目标。**轮询** 每次移动起点，按顺序寻找可用目标。冷却按供应商记录和模型 ID 共享。
- 上游连接失败、超时、限流、部分鉴权错误、5xx 或首个有效流式事件前出错时尝试下一项。上游的普通参数错误不会盲目重试。冷却遵循有效的数字型 `Retry-After`，最长 300 秒。开始向调用方输出后不再重放。
- 新请求读取当前路由。部署时自动签发的密钥只能使用一组路由，模型参数不能把它切到另一组。重新部署会替换上一个自动密钥，回滚会恢复先前部署的密钥和路由引用。若旧密钥疑似泄漏，请重新部署新密钥，避免回滚至泄漏的版本。
- 「本地网关」展示本次解锁以来的请求数、最终失败数、进行中请求数、上游报告的 Token 用量和最近 100 条上游尝试。故障转移时一次请求对应多次尝试。部分服务不返回用量，统计不能代替账单。

## 接入本机应用

在「本地网关」创建单路由密钥，密钥只显示一次。需要按模型动态选组时才授权全部路由，并在请求中设置 `model` 为组名或 `group/组名`。模型列表会按密钥范围过滤。在网关页面撤销密钥可阻止新的调用。

| 客户端 | 基础地址 | 认证 |
| --- | --- | --- |
| OpenAI SDK | `http://127.0.0.1:17431/v1` | `Authorization: Bearer …` |
| Anthropic SDK | `http://127.0.0.1:17431` | `x-api-key` 或 Bearer |
| Gemini | `http://127.0.0.1:17431` | 推荐 `x-goog-api-key` |

例如，将本机网关密钥放入当前进程的 `RELAY_KEY` 环境变量，在已创建 `coding` 路由组时运行以下 Python 示例。模型列表请求不会调用供应商，第二个请求可能产生费用。

```python
import os
import httpx

with httpx.Client(
    base_url="http://127.0.0.1:17431/v1/",
    headers={"Authorization": "Bearer " + os.environ["RELAY_KEY"]},
    trust_env=False,
    timeout=180,
) as client:
    print(client.get("models").raise_for_status().json())
    response = client.post("responses", json={"model": "coding", "input": "Reply with OK."})
    print(response.raise_for_status().json())
```

## 协议边界

| 客户端请求 | 原生上游 | 其他上游 |
| --- | --- | --- |
| OpenAI Responses | JSON、SSE、`/compact`、`/input_tokens` | Chat Completions、Messages |
| OpenAI Chat Completions | JSON、SSE | Responses、Messages |
| Anthropic Messages | JSON、SSE、`/count_tokens` | Responses、Chat Completions |
| Gemini | 生成、流式生成、计数、模型列表 | 暂不转换 |

跨协议转换支持常见文本、图片输入、函数调用和工具结果。工具由客户端执行。托管工具、供应商原生推理块、缓存、计数与压缩等专有能力应走原生接口。尚未提供 WebSocket、厂商订阅登录、OAuth 代管或 Gemini 跨协议转换。推理请求体上限 32 MiB，上游响应上限 64 MiB。

原生 Responses 的 `previous_response_id` 绑定初始账号和模型，避免将有状态请求轮询到其他供应商。进程只在内存保留最近 1,024 个关联的摘要，锁定会清空。无法确定同一上游时可能收到 409，请发送完整历史或重新开会话。

协议细节参考 [OpenAI Responses](https://developers.openai.com/api/reference/resources/responses/streaming-events)、[Anthropic 流式事件](https://platform.claude.com/docs/en/build-with-claude/streaming) 和 [Gemini API](https://ai.google.dev/api/generate-content)。
