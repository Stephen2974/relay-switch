"""Exercise both sides of the ASGI gateway without network access."""

import asyncio
import json
from contextlib import asynccontextmanager
from itertools import permutations

import httpx
import pytest

from relay.gateway import Gateway

BEARER = {"Authorization": "Bearer route-secret"}
ALL = {"Authorization": "Bearer all-secret"}
TEXT = "回声\u2028换行"
SCHEMA = {"type": "object", "properties": {"n": {"type": "number"}}}
API = {
    "chat": "/v1/chat/completions",
    "anthropic": "/v1/messages",
    "openai": "/v1/responses",
    "gemini": "/v1beta/models/primary:generateContent",
}
PAIRS = list(permutations(("chat", "openai", "anthropic"), 2))


def _config(*protocols, strategy):
    providers = [
        {
            "id": f"p{i}",
            "name": f"Provider {i}",
            "protocol": protocol,
            "baseUrl": f"https://upstream{i}.test",
            "apiKey": f"private-{i}",
        }
        for i, protocol in enumerate(protocols)
    ]
    targets = [{"providerId": p["id"], "model": f"actual-{i}"} for i, p in enumerate(providers)]
    return {
        "providers": providers,
        "routes": [
            {"id": "1", "name": "primary", "strategy": strategy, "targets": targets},
            {
                "id": "2",
                "name": "secondary",
                "strategy": "priority",
                "targets": [{"providerId": "p0", "model": "sensitive"}],
            },
        ],
        "keys": [
            {"token": "route-secret", "routeId": "1"},
            {"token": "all-secret", "routeId": "*"},
        ],
    }


@asynccontextmanager
async def routed(handler, *protocols, strategy="priority"):
    config = _config(*protocols, strategy=strategy)
    gateway = Gateway(lambda: config, transport=httpx.MockTransport(handler))
    try:
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=gateway.app), base_url="http://test.local"
        ) as http:
            yield http, gateway, config
    finally:
        await gateway.close()


def _data(r: httpx.Response):
    return [
        json.loads(line[6:])
        for line in r.text.split("\n")
        if line.startswith("data: ") and line != "data: [DONE]"
    ]


def _payload(client: str):
    user = {"role": "user", "content": "example"}
    if client == "openai":
        return {
            "model": "primary",
            "instructions": "instructions",
            "input": [
                user,
                {"type": "function_call", "call_id": "call_0", "name": "test", "arguments": "{}"},
                {"type": "function_call_output", "call_id": "call_0", "output": "result"},
            ],
            "tools": [{"type": "function", "name": "test", "parameters": SCHEMA}],
            "tool_choice": "auto",
            "parallel_tool_calls": False,
            "max_output_tokens": 10,
        }
    if client == "anthropic":
        return {
            "model": "primary",
            "system": [{"type": "text", "text": "instructions"}],
            "messages": [
                user,
                {
                    "role": "assistant",
                    "content": [{"type": "tool_use", "id": "call_0", "name": "test", "input": {}}],
                },
                {
                    "role": "user",
                    "content": [
                        {"type": "tool_result", "tool_use_id": "call_0", "content": "result"}
                    ],
                },
            ],
            "tools": [{"name": "test", "input_schema": SCHEMA}],
            "tool_choice": {"type": "auto", "disable_parallel_tool_use": True},
            "max_tokens": 10,
        }
    if client == "chat":
        return {
            "model": "primary",
            "messages": [
                {"role": "system", "content": "instructions"},
                user,
                {
                    "role": "assistant",
                    "tool_calls": [
                        {
                            "type": "function",
                            "id": "call_0",
                            "function": {"name": "test", "arguments": "{}"},
                        }
                    ],
                },
                {"role": "tool", "tool_call_id": "call_0", "content": "result"},
            ],
            "tools": [{"type": "function", "function": {"name": "test", "parameters": SCHEMA}}],
            "tool_choice": "auto",
            "parallel_tool_calls": False,
            "max_tokens": 10,
        }
    return {"contents": [{"parts": [{"text": "example"}]}]}


def _result(protocol: str):
    if protocol == "openai":
        return {
            "id": "resp_123",
            "object": "response",
            "status": "completed",
            "model": "actual-0",
            "output": [
                {"type": "message", "content": [{"type": "output_text", "text": TEXT}]},
                {
                    "type": "function_call",
                    "name": "test",
                    "call_id": "call_1",
                    "arguments": '{"n":7}',
                },
            ],
            "usage": {"input_tokens": 12, "output_tokens": 3},
        }
    if protocol == "anthropic":
        return {
            "id": "msg_123",
            "type": "message",
            "model": "actual-0",
            "stop_reason": "tool_use",
            "content": [
                {"type": "text", "text": TEXT},
                {"type": "tool_use", "name": "test", "id": "call_1", "input": {"n": 7}},
            ],
            "usage": {"input_tokens": 12, "output_tokens": 3},
        }
    if protocol == "chat":
        return {
            "id": "chat_123",
            "object": "chat.completion",
            "model": "actual-0",
            "choices": [
                {
                    "index": 0,
                    "finish_reason": "tool_calls",
                    "message": {
                        "role": "assistant",
                        "content": TEXT,
                        "tool_calls": [
                            {
                                "id": "call_1",
                                "type": "function",
                                "function": {"name": "test", "arguments": '{"n":7}'},
                            }
                        ],
                    },
                }
            ],
            "usage": {"prompt_tokens": 12, "completion_tokens": 3},
        }
    return {
        "candidates": [{"content": {"parts": [{"text": TEXT}]}, "finishReason": "STOP"}],
        "usageMetadata": {"promptTokenCount": 12, "candidatesTokenCount": 3},
    }


def _stream_events(protocol: str):
    reply = _result(protocol)
    if protocol == "openai":
        return [
            {"type": "response.created", "response": {"status": "in_progress"}},
            {"type": "response.output_text.delta", "delta": TEXT, "output_index": 0},
            {
                "type": "response.output_item.added",
                "output_index": 1,
                "item": {**reply["output"][1], "arguments": ""},
            },
            {
                "type": "response.function_call_arguments.delta",
                "output_index": 1,
                "delta": '{"n":7}',
            },
            {"type": "response.output_item.done", "output_index": 1, "item": reply["output"][1]},
            {"type": "response.completed", "response": reply},
        ]
    if protocol == "anthropic":
        return [
            {"type": "message_start", "message": {"usage": {"input_tokens": 12}}},
            {
                "type": "content_block_start",
                "index": 0,
                "content_block": {"type": "text", "text": ""},
            },
            {
                "type": "content_block_delta",
                "index": 0,
                "delta": {"type": "text_delta", "text": TEXT},
            },
            {"type": "content_block_stop", "index": 0},
            {
                "type": "content_block_start",
                "index": 1,
                "content_block": {**reply["content"][1], "input": {}},
            },
            {
                "type": "content_block_delta",
                "index": 1,
                "delta": {"type": "input_json_delta", "partial_json": '{"n":7}'},
            },
            {"type": "content_block_stop", "index": 1},
            {
                "type": "message_delta",
                "delta": {"stop_reason": "tool_use"},
                "usage": {"output_tokens": 3},
            },
            {"type": "message_stop"},
        ]
    if protocol == "chat":
        return [
            {"choices": [{"delta": {"content": TEXT}}]},
            {
                "choices": [
                    {
                        "delta": {
                            "tool_calls": [
                                {
                                    "index": 0,
                                    "id": "call_1",
                                    "function": {"name": "test", "arguments": '{"n":'},
                                }
                            ]
                        }
                    }
                ]
            },
            {
                "choices": [
                    {"delta": {"tool_calls": [{"index": 0, "function": {"arguments": "7}"}}]}}
                ]
            },
            {"choices": [{"delta": {}, "finish_reason": "tool_calls"}]},
            {"choices": [], "usage": reply["usage"]},
        ]
    return [reply]


class Fragmented(httpx.AsyncByteStream):
    closed = False

    def __init__(self, protocol):
        data = ": keepalive\r\n\r\n"
        for obj in _stream_events(protocol):
            if "type" in obj:
                data += f"event: {obj['type']}\r\n"
            data += "data: " + json.dumps(obj, ensure_ascii=False) + "\r\n\r\n"
        if protocol == "chat":
            data += "data: [DONE]\r\n\r\n"
        self.data = data.encode()

    async def __aiter__(self):
        for i in range(0, len(self.data), 5):
            yield self.data[i : i + 5]

    async def aclose(self):
        self.closed = True


async def test_auth_scopes_model_list_and_reset():
    calls = []

    def handler(req):
        calls.append(json.loads(req.content)["model"])
        return httpx.Response(200, json=_result("chat"))

    async with routed(handler, "chat") as (http, gateway, config):
        for headers in ({}, {"X-API-Key": "bad"}, {**BEARER, "x-api-key": "all-secret"}):
            assert (await http.post(API["chat"], headers=headers, json={})).status_code == 401
            assert (await http.get("/v1/models", headers=headers)).status_code == 401
        for key, expected in ((ALL, ["primary", "secondary"]), (BEARER, ["primary"])):
            listed = await http.get("/v1/models", headers=key)
            assert [item["id"] for item in listed.json()["data"]] == expected
        assert (
            await http.post(API["chat"], headers=ALL, json={"model": "unknown"})
        ).status_code == 404
        assert not calls
        await http.post(API["chat"], headers=BEARER, json={"model": "secondary"})
        await http.post(API["chat"], headers=ALL, json={"model": "group/secondary"})
        assert calls == ["actual-0", "sensitive"]
        config["keys"].pop()
        assert (
            await http.post(API["chat"], headers=ALL, json={"model": "primary"})
        ).status_code == 401
        gateway.get_config = lambda: None
        gateway.reset()
        assert (await http.post(API["chat"], headers=BEARER, json={})).status_code == 503
        assert not gateway.stats()["events"]


@pytest.mark.parametrize("protocol", API)
@pytest.mark.parametrize("streaming", [True, False])
async def test_native_protocol(protocol, streaming):
    stream = Fragmented(protocol)
    payload = _payload(protocol)
    headers = {
        **BEARER,
        "Cookie": "dont=leak",
        "X-Forwarded-For": "user",
        "anthropic-beta": "example-beta",
    }
    path = API[protocol]
    if protocol == "gemini":
        headers.pop("Authorization")
        path = (
            path.replace(
                "generateContent", "streamGenerateContent" if streaming else "generateContent"
            )
            + "?key=route-secret"
        )
    else:
        payload["stream"] = streaming
    expected = path.split("?")[0].replace("primary", "actual-0")

    def handler(req):
        assert req.url.path == expected
        assert "cookie" not in req.headers and "x-forwarded-for" not in req.headers
        assert "route-secret" not in str(req.headers.raw) + str(req.url)
        assert ("anthropic-beta" in req.headers) == (protocol == "anthropic")
        if protocol == "gemini":
            assert req.headers["x-goog-api-key"] == "private-0"
            assert dict(req.url.params) == ({"alt": "sse"} if streaming else {})
            assert json.loads(req.content) == payload
        else:
            assert json.loads(req.content) == {**payload, "model": "actual-0"}
            if protocol == "anthropic":
                assert req.headers["x-api-key"] == "private-0"
                assert req.headers["anthropic-version"] == "2023-06-01"
            else:
                assert req.headers["authorization"] == "Bearer private-0"
        response_headers = {"set-cookie": "foo=bar", "X-API-Key": "private-0"}
        if streaming:
            return httpx.Response(200, stream=stream, headers=response_headers)
        return httpx.Response(200, json=_result(protocol), headers=response_headers)

    async with routed(handler, protocol) as (http, gateway, _):
        r = await http.post(path, headers=headers, json=payload)
        assert r.status_code == 200
        assert "set-cookie" not in r.headers and "x-api-key" not in r.headers
        if streaming:
            assert _data(r) == _stream_events(protocol)
            assert stream.closed
        else:
            assert r.json() == _result(protocol)
        stats = gateway.stats()
        assert (stats["requests"], stats["failures"], stats["active"]) == (1, 0, 0)
        assert (stats["inputTokens"], stats["outputTokens"]) == (12, 3)
        assert "private-" not in str(stats) and "example" not in str(stats)


@pytest.mark.parametrize("client,upstream", PAIRS)
@pytest.mark.parametrize("streaming", [True, False])
async def test_cross_protocol(client, upstream, streaming):
    def handler(req):
        assert req.url.path == API[upstream]
        body = json.loads(req.content)
        assert body["model"] == "actual-0"
        assert body["stream"] is streaming
        assert "instructions" in str(body) and "example" in str(body)
        if upstream == "chat":
            assert body["messages"][-1]["role"] == "tool"
            assert body["messages"][-1]["tool_call_id"] == "call_0"
            assert body["tools"][0]["function"]["parameters"] == SCHEMA
            assert body["max_tokens"] == 10 and not body["parallel_tool_calls"]
        elif upstream == "openai":
            assert body["input"][-1]["type"] == "function_call_output"
            assert body["input"][-1]["call_id"] == "call_0"
            assert body["tools"][0]["parameters"] == SCHEMA
            assert body["max_output_tokens"] == 10 and not body["parallel_tool_calls"]
        else:
            assert body["messages"][-1]["content"][0]["type"] == "tool_result"
            assert body["messages"][-1]["content"][0]["tool_use_id"] == "call_0"
            assert body["tools"][0]["input_schema"] == SCHEMA
            assert body["max_tokens"] == 10 and body["tool_choice"]["disable_parallel_tool_use"]
        if streaming:
            return httpx.Response(200, stream=Fragmented(upstream))
        return httpx.Response(200, json=_result(upstream))

    async with routed(handler, upstream) as (http, gateway, _):
        payload = {**_payload(client), "stream": streaming}
        if client == "chat" and streaming:
            payload["stream_options"] = {"include_usage": True}
        r = await http.post(API[client], headers=BEARER, json=payload)
        assert r.status_code == 200, r.text
        if streaming:
            events = _data(r)
            if client == "openai":
                assert [e["sequence_number"] for e in events] == list(range(len(events)))
                assert events[-1]["type"] == "response.completed"
                assert any(
                    e["type"] == "response.output_text.delta" and e["delta"] == TEXT for e in events
                )
                assert events[-1]["response"]["output"][1]["arguments"] == '{"n":7}'
            elif client == "anthropic":
                assert events[0]["type"] == "message_start"
                assert events[-2]["delta"]["stop_reason"] == "tool_use"
                assert events[-1]["type"] == "message_stop"
                assert [e["delta"] for e in events if e["type"] == "content_block_delta"] == [
                    {"type": "text_delta", "text": TEXT},
                    {"type": "input_json_delta", "partial_json": '{"n":7}'},
                ]
            else:
                assert events[1]["choices"][0]["delta"]["content"] == TEXT
                assert events[2]["choices"][0]["delta"]["tool_calls"][0]["id"] == "call_1"
                assert events[-1]["usage"]["completion_tokens"] == 3
                assert r.text.endswith("data: [DONE]\n\n")
        else:
            result = r.json()
            assert result["model"] == "primary"
            if client == "chat":
                assert result["choices"] == _result("chat")["choices"]
            elif client == "openai":
                assert result["output"][0]["content"][0]["text"] == TEXT
                assert result["output"][1]["arguments"] == '{"n":7}'
            else:
                assert result["content"] == _result("anthropic")["content"]
        stats = gateway.stats()
        assert (stats["inputTokens"], stats["outputTokens"]) == (12, 3)
        assert stats["failures"] == 0


@pytest.mark.parametrize("error", [301, 401, 403, 429, 502, "timeout", "sse"])
async def test_fallback_before_commit_cooldown_no_redirect(error):
    calls = []

    def handler(req):
        calls.append(req.url.host)
        if req.url.host == "upstream0.test":
            if error == "timeout":
                raise httpx.ConnectTimeout("private-0")
            if error == "sse":
                return httpx.Response(200, content='event: error\ndata: {"error": "private-0"}\n\n')
            return httpx.Response(
                error,
                headers={"location": "https://untrusted.test", "retry-after": "30"},
                text="private-0",
            )
        assert req.headers["authorization"] == "Bearer private-1"
        return httpx.Response(200, stream=Fragmented("chat"))

    async with routed(handler, "chat", "chat") as (http, gateway, _):
        for _ in range(2):
            r = await http.post(API["chat"], headers=BEARER, json={"stream": True})
            assert r.status_code == 200 and "private" not in r.text
        assert calls == ["upstream0.test", "upstream1.test", "upstream1.test"]
        stats = gateway.stats()
        assert stats["failures"] == 0 and stats["requests"] == 2
        assert len(stats["events"]) == 3 and len(stats["cooldowns"]) == 1
        assert "private" not in str(stats)


async def test_never_replays_partial_output():
    calls = []

    def handler(req):
        calls.append(req.url.host)
        return httpx.Response(
            200,
            content='data: {"choices":[{"delta":{"content":"started"}}]}\n\nevent: error\ndata: {"error":"private-0"}\n\n',
        )

    async with routed(handler, "chat", "chat") as (http, gateway, _):
        r = await http.post(API["chat"], headers=BEARER, json={"stream": True})
        assert r.status_code == 200 and "started" in r.text
        assert "private" not in r.text and "error" in r.text
        assert len(calls) == 1 and gateway.stats()["failures"] == 1


async def test_round_robin_concurrent():
    calls = []

    async def handler(req):
        calls.append(req.url.host)
        await asyncio.sleep(0)
        return httpx.Response(200, json=_result("chat"))

    async with routed(handler, "chat", "chat", strategy="round_robin") as (http, gateway, _):
        await asyncio.gather(*(http.post(API["chat"], headers=BEARER, json={}) for _ in range(16)))
        assert calls == ["upstream0.test", "upstream1.test"] * 8
        assert gateway.stats()["active"] == 0


@pytest.mark.parametrize("streaming", [False, True])
async def test_previous_response_id_pins_provider_account_and_model(streaming):
    calls = []

    def handler(req):
        calls.append(req.url.host)
        if json.loads(req.content).get("stream"):
            return httpx.Response(200, stream=Fragmented("openai"))
        return httpx.Response(200, json=_result("openai"))

    async with routed(handler, "openai", "openai", strategy="round_robin") as (
        http,
        gateway,
        config,
    ):
        first = {"model": "primary", "input": "first", "stream": streaming}
        follow = {"model": "primary", "previous_response_id": "resp_123", "input": "follow-up"}
        assert (await http.post(API["openai"], headers=BEARER, json=first)).status_code == 200
        assert (await http.post(API["openai"], headers=BEARER, json=follow)).status_code == 200
        assert (await http.post(API["openai"], headers=ALL, json=follow)).status_code == 409
        assert "resp_123" not in str(gateway.affinity)
        config["providers"][0]["apiKey"] = "new-account"
        assert (await http.post(API["openai"], headers=BEARER, json=follow)).status_code == 409
        assert calls == ["upstream0.test", "upstream0.test"]
        gateway.reset()
        assert not gateway.affinity


async def test_lock_while_upstream_pending():
    pending, release = asyncio.Event(), asyncio.Event()

    async def handler(_):
        pending.set()
        await release.wait()
        return httpx.Response(200, json=_result("openai"))

    async with routed(handler, "openai") as (http, gateway, _):
        task = asyncio.create_task(http.post(API["openai"], headers=BEARER, json={"input": "hi"}))
        await asyncio.wait_for(pending.wait(), 2)
        assert gateway.stats()["active"] == 1
        gateway.reset()
        release.set()
        reply = await task
        assert reply.status_code == 503
        assert not gateway.stats()["events"] and not gateway.affinity
        assert gateway.stats()["active"] == 0


async def test_delta_arrives_before_upstream_finishes():
    """An in-process ASGI client that acknowledges a midstream text delta."""
    received = asyncio.Event()

    class Handshake(httpx.AsyncByteStream):
        async def __aiter__(self):
            yield b'data: {"choices":[{"delta":{"content":"hello"}}]}\n\n'
            await asyncio.wait_for(received.wait(), 2)
            yield b'data: {"choices":[{"delta":{},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n'

    async def send(message):
        if b"response.output_text.delta" in message.get("body", b""):
            received.set()

    async def receive():
        return {"type": "http.request", "body": b'{"input":"prompt","stream":true}'}

    scope = {
        "type": "http",
        "asgi": {"version": "3.0", "spec_version": "2.4"},
        "method": "POST",
        "scheme": "http",
        "path": "/v1/responses",
        "headers": [(b"authorization", b"Bearer route-secret")],
        "query_string": b"",
    }
    async with routed(lambda _: httpx.Response(200, stream=Handshake()), "chat") as (_, gateway, _):
        await gateway.app(scope, receive, send)
        assert received.is_set()
        assert gateway.stats()["failures"] == 0


@pytest.mark.parametrize("code", [400, 429, 502])
async def test_sanitized_rejection_and_cooldown(code):
    calls = []

    def handler(req):
        calls.append(req.url.host)
        return httpx.Response(code, text="sensitive upstream details")

    async with routed(handler, "chat", "chat") as (http, gateway, _):
        r = await http.post(API["chat"], headers=BEARER, json={})
        assert r.status_code == code and "sensitive" not in r.text
        if code == 400:
            assert calls == ["upstream0.test"] and not gateway.stats()["cooldowns"]
        else:
            r = await http.post(API["chat"], headers=BEARER, json={})
            assert r.status_code == 503 and int(r.headers["retry-after"]) > 0
            assert len(calls) == 2


@pytest.mark.parametrize(
    "protocol,action",
    [("anthropic", "/count_tokens"), ("openai", "/compact"), ("openai", "/input_tokens")],
)
async def test_native_only_special_endpoints(protocol, action):
    def handler(req):
        assert str(req.url) == "https://upstream1.test" + API[protocol] + action
        assert json.loads(req.content)["model"] == "actual-1"
        return httpx.Response(200, json={"input_tokens": 15})

    async with routed(handler, "chat", protocol) as (http, _, config):
        config["providers"][1]["baseUrl"] += "/v1/"
        r = await http.post(API[protocol] + action, headers=BEARER, json={})
        assert r.status_code == 200 and r.json()["input_tokens"] == 15


async def test_gemini_count_and_list():
    def handler(req):
        assert str(req.url) == "https://upstream0.test/v1beta/models/actual-0:countTokens"
        assert json.loads(req.content)["generateContentRequest"]["model"] == "models/actual-0"
        return httpx.Response(200, json={"totalTokens": 10})

    async with routed(handler, "gemini") as (http, _, config):
        config["providers"][0]["baseUrl"] += "/v1beta"
        key = {"x-goog-api-key": "route-secret"}
        models = (await http.get("/v1beta/models", headers=key)).json()["models"]
        assert [m["name"] for m in models] == ["models/primary"]
        r = await http.post(
            "/v1beta/models/unknown:countTokens",
            headers=key,
            json={"generateContentRequest": {"model": "models/unknown"}},
        )
        assert r.json() == {"totalTokens": 10}
        assert (await http.post(API["chat"], headers=key, json={})).status_code == 400


async def test_reject_nonportable_state_missing_fields_and_bad_json():
    async with routed(lambda _: pytest.fail("No upstream request expected"), "chat") as (
        http,
        _,
        _,
    ):
        for data in (
            "[]",
            "null",
            '{"model":[]}',
            "{",
            "{}",
            '{"input":"hi","previous_response_id":"sensitive"}',
        ):
            r = await http.post(API["openai"], headers=BEARER, content=data)
            assert r.status_code == 400
            assert "sensitive" not in r.text
