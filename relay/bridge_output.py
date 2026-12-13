"""Normalize model replies and translate the wire events consumed by CLIs.

Text is emitted on arrival. Parallel tool calls can have interleaved JSON
fragments in Chat and disjoint blocks in Messages. Assemble each call before
emitting its block, ensuring partial input never becomes an executable call.
"""

from __future__ import annotations

import json
import time
import uuid
from dataclasses import dataclass, field

from .bridge import compact


def _id(prefix: str) -> str:
    return prefix + "_" + uuid.uuid4().hex


def event(name: str, payload: dict | str) -> bytes:
    prefix = f"event: {name}\n" if name else ""
    data = compact(payload) if isinstance(payload, dict) else payload
    # A native upstream may split a JSON object across several data lines.
    return (prefix + "".join("data: " + line + "\n" for line in data.split("\n")) + "\n").encode()


@dataclass
class Usage:
    prompt: int = 0
    output: int = 0

    def read(self, payload: dict):
        record = payload.get("response") or payload.get("message") or payload
        usage = record.get("usage") or record.get("usageMetadata") or {}
        for name in ("input_tokens", "prompt_tokens", "promptTokenCount"):
            if isinstance(usage.get(name), int):
                self.prompt = max(self.prompt, usage[name])
        for name in ("output_tokens", "completion_tokens", "candidatesTokenCount"):
            if isinstance(usage.get(name), int):
                self.output = max(self.output, usage[name])

    def tokens(self, client: str) -> dict:
        if client == "chat":
            return {
                "prompt_tokens": self.prompt,
                "completion_tokens": self.output,
                "total_tokens": self.prompt + self.output,
            }
        data = {"input_tokens": self.prompt, "output_tokens": self.output}
        if client == "openai":
            data.update(
                total_tokens=self.prompt + self.output,
                input_tokens_details={"cached_tokens": 0},
                output_tokens_details={"reasoning_tokens": 0},
            )
        return data


@dataclass
class Call:
    id: str
    name: str
    arguments: list[str] = field(default_factory=list)
    item_id: str = field(default_factory=lambda: _id("fc"))

    def output(self, client: str, custom: set[str]) -> dict:
        args = "".join(self.arguments) or "{}"
        if client == "chat":
            return {
                "id": self.id,
                "type": "function",
                "function": {"name": self.name, "arguments": args},
            }
        if client == "anthropic":
            parsed = json.loads(args)
            if not isinstance(parsed, dict):
                raise TypeError("Invalid tool input")
            return {"id": self.id, "type": "tool_use", "name": self.name, "input": parsed}
        result = {"id": self.item_id, "name": self.name, "call_id": self.id, "status": "completed"}
        if self.name in custom:
            value = json.loads(args)["input"]
            if not isinstance(value, str):
                raise TypeError("Invalid tool input")
            return {**result, "type": "custom_tool_call", "input": value}
        return {**result, "type": "function_call", "arguments": args}


class Reply:
    def __init__(self, client: str, model: str, custom: set[str], usage: Usage):
        self.client = client
        self.model = model
        self.custom = custom
        self.usage = usage
        self.id = _id({"chat": "chatcmpl", "openai": "resp", "anthropic": "msg"}[client])
        self.created = int(time.time())
        self.message_id = _id("msg")
        self.text: list[str] = []
        self.calls: dict[int, Call] = {}
        self.sequence = 0
        self.reason = None

    def _responses_item(self, index: int, item: dict):
        kind = item["type"]
        if kind == "function_call":
            call = self.calls.setdefault(index, Call(item["call_id"], item["name"]))
            if item.get("arguments"):
                call.arguments = [item["arguments"]]
        elif kind not in ("message", "reasoning"):
            raise ValueError("Unsupported output item")

    def _anthropic_item(self, index: int, part: dict):
        if part["type"] == "tool_use":
            call = Call(part["id"], part["name"])
            if part["input"]:
                call.arguments.append(compact(part["input"]))
            self.calls[index] = call
        elif part["type"] == "text" and part.get("text"):
            self.text.append(part["text"])

    def _chat_item(self, m: dict):
        if text := m.get("content") or m.get("refusal"):
            if not isinstance(text, str):
                raise TypeError("Invalid response text")
            self.text.append(text)
        for i, chunk in enumerate(m.get("tool_calls") or []):
            index = chunk.get("index", i)
            fn = chunk.get("function") or {}
            if index not in self.calls:
                self.calls[index] = Call(chunk["id"], fn["name"])
            if args := fn.get("arguments"):
                self.calls[index].arguments.append(args)

    def _responses_done(self, record: dict):
        if record["status"] not in ("completed", "incomplete"):
            raise ValueError("No completion")
        details = record.get("incomplete_details") or {}
        self.reason = details.get("reason") or "stop"
        full_text = []
        for i, item in enumerate(record.get("output", [])):
            self._responses_item(i, item)
            if item["type"] == "message":
                full_text.extend(p.get("text") or p.get("refusal") or "" for p in item["content"])
        if not self.text:
            self.text.extend(t for t in full_text if t)

    def read(self, upstream: str, body: dict):
        """Read one complete nonstreaming response."""
        if upstream == "anthropic":
            self.reason = body["stop_reason"]
            for index, part in enumerate(body["content"]):
                self._anthropic_item(index, part)
        elif upstream == "openai":
            self._responses_done(body)
        else:
            choice = body["choices"][0]
            self.reason = choice["finish_reason"]
            self._chat_item(choice["message"])
        self.usage.read(body)
        return self.render()

    def feed(self, upstream: str, payload: dict):
        """Consume one upstream SSE event and yield only new text."""
        before = len(self.text)
        self.usage.read(payload)
        kind = payload.get("type")
        if upstream == "anthropic":
            delta = payload.get("delta", {})
            if kind == "content_block_start":
                self._anthropic_item(payload["index"], payload["content_block"])
            elif kind == "content_block_delta":
                if delta["type"] == "text_delta" and delta["text"]:
                    self.text.append(delta["text"])
                elif delta["type"] == "input_json_delta":
                    self.calls[payload["index"]].arguments.append(delta["partial_json"])
            elif kind == "message_delta" and delta.get("stop_reason"):
                self.reason = delta["stop_reason"]
        elif upstream == "openai":
            if kind in ("response.output_item.added", "response.output_item.done"):
                self._responses_item(payload["output_index"], payload["item"])
            elif (
                kind in ("response.output_text.delta", "response.refusal.delta")
                and payload["delta"]
            ):
                self.text.append(payload["delta"])
            elif kind == "response.function_call_arguments.delta":
                self.calls[payload["output_index"]].arguments.append(payload["delta"])
            elif kind == "response.function_call_arguments.done":
                self.calls[payload["output_index"]].arguments = [payload["arguments"]]
            elif kind in ("response.completed", "response.incomplete"):
                self._responses_done(payload["response"])
        else:
            if choices := payload.get("choices"):
                choice = choices[0]
                self.reason = choice.get("finish_reason") or self.reason
                self._chat_item(choice["delta"])
        if len(self.text) > before:
            yield from self._text_delta("".join(self.text[before:]), first=before == 0)

    def _common(self) -> dict:
        return {"id": self.id, "model": self.model}

    def _message(self, status: str, content: list) -> dict:
        return {
            "id": self.message_id,
            "type": "message",
            "role": "assistant",
            "status": status,
            "content": content,
        }

    def render(self, *, started: bool = False) -> dict:
        if not started and not self.reason:
            raise ValueError("Upstream stream ended before completion")
        truncated = self.reason in ("length", "max_tokens", "max_output_tokens", "content_filter")
        text = "" if started else "".join(self.text)
        tools = (
            []
            if started or truncated
            else [call.output(self.client, self.custom) for _, call in sorted(self.calls.items())]
        )
        if self.client == "chat":
            reason = "tool_calls" if tools else "stop"
            if truncated:
                reason = "content_filter" if self.reason == "content_filter" else "length"
            message = {"role": "assistant", "content": text or None}
            if tools:
                message["tool_calls"] = tools
            return {
                **self._common(),
                "object": "chat.completion",
                "created": self.created,
                "choices": [{"index": 0, "message": message, "finish_reason": reason}],
                "usage": self.usage.tokens(self.client),
            }
        if self.client == "anthropic":
            reason = "tool_use" if tools else "end_turn"
            if truncated:
                reason = "refusal" if self.reason == "content_filter" else "max_tokens"
            return {
                **self._common(),
                "type": "message",
                "role": "assistant",
                "stop_reason": None if started else reason,
                "stop_sequence": None,
                "content": ([{"type": "text", "text": text}] if text else []) + tools,
                "usage": self.usage.tokens(self.client),
            }
        status = "in_progress" if started else ("incomplete" if truncated else "completed")
        output = []
        if text:
            output.append(
                self._message(status, [{"type": "output_text", "text": text, "annotations": []}])
            )
        return {
            **self._common(),
            "object": "response",
            "created_at": self.created,
            "status": status,
            "output": output + tools,
            "usage": None if started else self.usage.tokens(self.client),
            "error": None,
            "incomplete_details": {
                "reason": "content_filter"
                if self.reason == "content_filter"
                else "max_output_tokens"
            }
            if truncated
            else None,
            "parallel_tool_calls": True,
            "tool_choice": "auto",
            "tools": [],
        }

    def _named(self, kind: str, **fields) -> bytes:
        if self.client == "openai":
            fields["sequence_number"] = self.sequence
            self.sequence += 1
        return event(kind, {"type": kind, **fields})

    def _chat(self, delta: dict, finish=None, usage=None):
        data = {**self._common(), "object": "chat.completion.chunk", "created": self.created}
        if usage is not None:
            data.update(usage=usage, choices=[])
        else:
            data["choices"] = [{"index": 0, "delta": delta, "finish_reason": finish}]
        return event("", data)

    def start(self):
        if self.client == "anthropic":
            yield self._named("message_start", message=self.render(started=True))
        elif self.client == "openai":
            response = self.render(started=True)
            yield self._named("response.created", response=response)
            yield self._named("response.in_progress", response=response)
        else:
            yield self._chat({"role": "assistant", "content": ""})

    def _text_delta(self, text: str, first: bool):
        if self.client == "anthropic":
            if first:
                yield self._named(
                    "content_block_start", index=0, content_block={"type": "text", "text": ""}
                )
            yield self._named(
                "content_block_delta", index=0, delta={"type": "text_delta", "text": text}
            )
        elif self.client == "openai":
            dest = {"output_index": 0, "item_id": self.message_id, "content_index": 0}
            if first:
                yield self._named(
                    "response.output_item.added",
                    output_index=0,
                    item=self._message("in_progress", []),
                )
                yield self._named(
                    "response.content_part.added",
                    **dest,
                    part={"type": "output_text", "text": "", "annotations": []},
                )
            yield self._named("response.output_text.delta", **dest, delta=text, logprobs=[])
        else:
            yield self._chat({"content": text})

    def finish(self, *, include_usage: bool = False):
        final = self.render()
        if self.client == "chat":
            choice = final["choices"][0]
            for i, tool in enumerate(choice["message"].get("tool_calls", [])):
                yield self._chat({"tool_calls": [{"index": i, **tool}]})
            yield self._chat({}, finish=choice["finish_reason"])
            if include_usage:
                yield self._chat({}, usage=final["usage"])
            yield event("", "[DONE]")
        elif self.client == "anthropic":
            for i, block in enumerate(final["content"]):
                if block["type"] == "tool_use":
                    yield self._named(
                        "content_block_start", index=i, content_block={**block, "input": {}}
                    )
                    yield self._named(
                        "content_block_delta",
                        index=i,
                        delta={"type": "input_json_delta", "partial_json": compact(block["input"])},
                    )
                yield self._named("content_block_stop", index=i)
            yield self._named(
                "message_delta",
                delta={"stop_reason": final["stop_reason"], "stop_sequence": None},
                usage=final["usage"],
            )
            yield self._named("message_stop")
        else:
            for i, item in enumerate(final["output"]):
                dest = {"output_index": i, "item_id": item["id"]}
                if item["type"] == "message":
                    part = item["content"][0]
                    yield self._named(
                        "response.output_text.done",
                        **dest,
                        content_index=0,
                        text=part["text"],
                        logprobs=[],
                    )
                    yield self._named(
                        "response.content_part.done", **dest, content_index=0, part=part
                    )
                else:
                    field = "input" if item["type"] == "custom_tool_call" else "arguments"
                    topic = f"response.{item['type']}_{field}"
                    yield self._named(
                        "response.output_item.added",
                        output_index=i,
                        item={**item, "status": "in_progress", field: ""},
                    )
                    yield self._named(topic + ".delta", **dest, delta=item[field])
                    yield self._named(topic + ".done", **dest, **{field: item[field]})
                yield self._named("response.output_item.done", output_index=i, item=item)
            yield self._named("response." + final["status"], response=final)
