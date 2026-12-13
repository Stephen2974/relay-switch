"""Stateless request translation for the three coding-agent APIs.

Native requests bypass this module. Chat messages are the intermediate format
for text, images and client-side tools. Provider-specific reasoning, caching
and optional hosted tools are not portable. Never send a conversation handle
to a different provider or pretend to have retrieved its history.
"""

from __future__ import annotations

import json
from dataclasses import dataclass, field


def compact(value: object) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"), allow_nan=False)


def _pick(obj: dict, *keys: str) -> dict:
    return {key: obj[key] for key in keys if obj.get(key) is not None}


def _parts(value: list | str | None) -> list:
    if not value:
        return []
    if isinstance(value, str):
        return [{"type": "text", "text": value}]
    if not isinstance(value, list):
        raise TypeError("Invalid content")
    return value


def _chat_part(part: dict) -> dict:
    kind = part["type"]
    if kind in ("input_text", "output_text", "text"):
        return {"type": "text", "text": part["text"]}
    if kind == "input_image":
        image = {"url": part["image_url"], **_pick(part, "detail")}
    elif kind == "image":
        source = part["source"]
        if source["type"] == "url":
            image = {"url": source["url"]}
        elif source["type"] == "base64":
            image = {"url": f"data:{source['media_type']};base64,{source['data']}"}
        else:
            raise ValueError("Image must be a URL or embedded")
    else:
        raise ValueError("Unsupported content block")
    return {"type": "image_url", "image_url": image}


def _chat_content(parts: list) -> str | list:
    if all(p["type"] == "text" for p in parts):
        return "\n".join(p["text"] for p in parts)
    return parts


def _tool_call(call_id: str, name: str, arguments: str) -> dict:
    return {"type": "function", "id": call_id, "function": {"name": name, "arguments": arguments}}


def _anthropic_messages(body: dict) -> list:
    messages = []
    if system := body.get("system"):
        messages.append(
            {"role": "system", "content": _chat_content([_chat_part(p) for p in _parts(system)])}
        )
    for message in body["messages"]:
        calls, parts = [], []
        for part in _parts(message["content"]):
            kind = part["type"]
            if kind == "tool_use":
                calls.append(_tool_call(part["id"], part["name"], compact(part["input"])))
            elif kind == "tool_result":
                result = [_chat_part(p) for p in _parts(part.get("content"))]
                if part.get("is_error"):
                    result.insert(0, {"type": "text", "text": "Tool error:"})
                messages.append(
                    {
                        "role": "tool",
                        "tool_call_id": part["tool_use_id"],
                        "content": _chat_content(result),
                    }
                )
            elif kind not in ("thinking", "redacted_thinking"):
                parts.append(_chat_part(part))
        if calls or parts:
            item = {"role": message["role"], "content": _chat_content(parts) if parts else None}
            if calls:
                item["tool_calls"] = calls
            messages.append(item)
    return messages


def _response_messages(body: dict) -> list:
    if any(
        body.get(key) for key in ("previous_response_id", "conversation", "background", "prompt")
    ):
        raise ValueError("Stateful requests require a native upstream")
    messages = []
    if instructions := body.get("instructions"):
        messages.append({"role": "system", "content": instructions})
    items = body["input"]
    if isinstance(items, str):
        return [*messages, {"role": "user", "content": items}]
    for item in items:
        kind = item.get("type", "message")
        if kind in ("function_call", "custom_tool_call"):
            args = (
                item["arguments"] if kind == "function_call" else compact({"input": item["input"]})
            )
            if not messages or messages[-1]["role"] != "assistant":
                messages.append({"role": "assistant", "content": None})
            messages[-1].setdefault("tool_calls", []).append(
                _tool_call(item["call_id"], item["name"], args)
            )
        elif kind in ("function_call_output", "custom_tool_call_output"):
            value = _chat_content([_chat_part(p) for p in _parts(item["output"])])
            messages.append({"role": "tool", "tool_call_id": item["call_id"], "content": value})
        elif kind == "message":
            value = _chat_content([_chat_part(p) for p in _parts(item["content"])])
            role = "system" if item["role"] == "developer" else item["role"]
            messages.append({"role": role, "content": value})
        elif kind != "reasoning":
            raise ValueError("Nonportable history item")
    return messages


def _chat_tools(body: dict, client: str, custom: set[str]) -> list:
    tools = []
    for tool in body.get("tools") or []:
        if client == "anthropic" and "input_schema" in tool:
            fn = {
                **_pick(tool, "name", "description", "strict"),
                "parameters": tool["input_schema"],
            }
        elif client == "openai" and tool["type"] == "function":
            fn = _pick(tool, "name", "description", "parameters", "strict")
        elif client == "openai" and tool["type"] == "custom":
            # Codex also offers free-form tools. Wrap their payload in a single
            # string field for APIs limited to JSON function arguments.
            custom.add(tool["name"])
            fn = {
                "name": tool["name"],
                "description": tool.get("description", "")
                + "\nUse the input string as the raw tool input.",
                "parameters": {
                    "type": "object",
                    "properties": {"input": {"type": "string"}},
                    "required": ["input"],
                    "additionalProperties": False,
                },
            }
        else:
            # Optional provider-hosted capabilities (e.g. web search).
            continue
        tools.append({"type": "function", "function": fn})
    return tools


def _as_chat(body: dict, client: str, custom: set[str]) -> dict:
    if client == "chat":
        if body.get("n", 1) != 1 or body.get("functions"):
            raise ValueError("Requires a native chat upstream")
        return body
    data = _pick(body, "stream", "top_p", "temperature", "parallel_tool_calls")
    if client == "anthropic":
        data["messages"] = _anthropic_messages(body)
        if "stop_sequences" in body:
            data["stop"] = body["stop_sequences"]
        data.update(_pick(body, "max_tokens"))
    else:
        data["messages"] = _response_messages(body)
        if body.get("max_output_tokens") is not None:
            data["max_tokens"] = body["max_output_tokens"]
        fmt = (body.get("text") or {}).get("format") or {}
        if fmt.get("type") == "json_schema":
            data["response_format"] = {
                "type": "json_schema",
                "json_schema": _pick(fmt, "name", "schema", "strict", "description"),
            }
        elif fmt.get("type") == "json_object":
            data["response_format"] = fmt
    tools = _chat_tools(body, client, custom)
    choice = body.get("tool_choice")
    if isinstance(choice, dict):
        if choice.get("disable_parallel_tool_use"):
            data["parallel_tool_calls"] = False
        if choice["type"] in ("function", "custom", "tool"):
            if not any(t["function"]["name"] == choice["name"] for t in tools):
                raise ValueError("Nonportable required tool")
            choice = {"type": "function", "function": {"name": choice["name"]}}
        elif choice["type"] in ("any", "auto", "none"):
            choice = "required" if choice["type"] == "any" else choice["type"]
        else:
            raise ValueError("Unsupported tool choice")
    if tools:
        data["tools"] = tools
        if choice:
            data["tool_choice"] = choice
    elif choice == "required":
        raise ValueError("No portable tools")
    return data


def _part(part: dict, target: str, role: str) -> dict:
    if part["type"] == "text":
        if target == "anthropic":
            return {"type": "text", "text": part["text"]}
        return {
            "type": "output_text" if role == "assistant" else "input_text",
            "text": part["text"],
        }
    if part["type"] != "image_url":
        raise ValueError("Unsupported content block")
    image = part["image_url"]
    url = image["url"]
    if target == "openai":
        return {"type": "input_image", "image_url": url, **_pick(image, "detail")}
    if url.startswith("data:"):
        media, data = url[5:].split(";base64,", 1)
        source = {"type": "base64", "media_type": media, "data": data}
    else:
        source = {"type": "url", "url": url}
    return {"type": "image", "source": source}


def _from_chat(data: dict, target: str) -> dict:
    anthropic = target == "anthropic"
    converted = _pick(data, "stream", "temperature", "top_p")
    limit = data.get("max_completion_tokens") or data.get("max_tokens")
    if anthropic:
        converted["max_tokens"] = limit or 8192
        if stop := data.get("stop"):
            converted["stop_sequences"] = [stop] if isinstance(stop, str) else stop
    else:
        converted["store"] = False
        if limit:
            converted["max_output_tokens"] = limit
        converted.update(_pick(data, "parallel_tool_calls"))
    fmt = data.get("response_format") or {}
    if fmt.get("type") == "json_schema":
        if anthropic:
            converted["output_config"] = {
                "format": {"type": "json_schema", "schema": fmt["json_schema"]["schema"]}
            }
        else:
            converted["text"] = {"format": {"type": "json_schema", **fmt["json_schema"]}}
    elif fmt.get("type") == "json_object":
        if anthropic:
            raise ValueError("A schema is required")
        converted["text"] = {"format": fmt}

    messages = []
    for m in data["messages"]:
        role = m["role"]
        content = [_part(p, target, role) for p in _parts(m.get("content"))]
        if anthropic and role in ("system", "developer"):
            converted.setdefault("system", []).extend(content)
            continue
        if role == "tool":
            if not anthropic:
                messages.append(
                    {
                        "type": "function_call_output",
                        "call_id": m["tool_call_id"],
                        "output": m["content"] if isinstance(m["content"], str) else content,
                    }
                )
                continue
            content = [
                {"type": "tool_result", "tool_use_id": m["tool_call_id"], "content": content}
            ]
            role = "user"
        if not anthropic and content:
            messages.append({"role": role, "content": content})
        for call in m.get("tool_calls") or []:
            fn = call["function"]
            if anthropic:
                content.append(
                    {
                        "type": "tool_use",
                        "id": call["id"],
                        "name": fn["name"],
                        "input": json.loads(fn["arguments"]),
                    }
                )
            else:
                messages.append(
                    {
                        "type": "function_call",
                        "call_id": call["id"],
                        "name": fn["name"],
                        "arguments": fn["arguments"],
                    }
                )
        if anthropic and content:
            if messages and messages[-1]["role"] == role:
                messages[-1]["content"].extend(content)
            else:
                messages.append({"role": role, "content": content})
    converted["messages" if anthropic else "input"] = messages
    if data.get("tools"):
        tools = []
        for tool in data["tools"]:
            fn = tool["function"]
            if anthropic:
                tools.append(
                    {
                        **_pick(fn, "name", "description"),
                        "input_schema": fn.get("parameters") or {"type": "object"},
                    }
                )
            else:
                tools.append({"type": "function", "strict": False, **fn})
        converted["tools"] = tools
        choice = data.get("tool_choice") or "auto"
        if isinstance(choice, dict):
            choice = {
                "type": "tool" if anthropic else "function",
                "name": choice["function"]["name"],
            }
        elif anthropic:
            choice = {"type": "any" if choice == "required" else choice}
        if anthropic and data.get("parallel_tool_calls") is False and choice["type"] != "none":
            choice["disable_parallel_tool_use"] = True
        converted["tool_choice"] = choice
    return converted


@dataclass
class Bridge:
    client: str
    upstream: str
    custom: set[str] = field(default_factory=set)

    def request(self, body: dict, model: str) -> dict:
        if self.client == self.upstream:
            data = body
        else:
            data = _as_chat(body, self.client, self.custom)
            if self.upstream != "chat":
                data = _from_chat(data, self.upstream)
            elif data.get("stream"):
                data["stream_options"] = {"include_usage": True}
        return {**data, "model": model}
