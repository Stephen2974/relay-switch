"""Loopback inference server. No management routes or filesystem access here."""

from __future__ import annotations

import hashlib
import json
import math
import re
import secrets
import time
from collections import OrderedDict, deque
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from functools import partial
from urllib.parse import quote

import httpx
from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse, StreamingResponse

from .bridge import Bridge
from .bridge_output import Reply, Usage, event

_REQUEST_LIMIT = 32 << 20
_REPLY_LIMIT = 64 << 20
_LINE_BREAK = re.compile(rb"\r\n?|\n")
_BAD_DATA = (
    ValueError,
    TypeError,
    KeyError,
    IndexError,
    AttributeError,
    OverflowError,
    RecursionError,
)
_SUFFIX = {"openai": "responses", "chat": "chat/completions", "anthropic": "messages"}
_GEMINI_OPS = {"generateContent", "streamGenerateContent", "countTokens"}
_HEADERS = {"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff"}


@dataclass(repr=False)
class _Attempt:
    route: str
    provider: dict
    model: str
    epoch: int
    token: str
    start: float = field(default_factory=time.monotonic)
    usage: Usage = field(default_factory=Usage)


def _error_data(client: str, status: int, message: str) -> dict:
    kind = {
        400: "invalid_request_error",
        401: "authentication_error",
        403: "permission_error",
        404: "not_found_error",
        413: "request_too_large",
        429: "rate_limit_error",
    }.get(status, "api_error")
    if client == "gemini":
        return {"error": {"code": status, "message": message}}
    if client == "anthropic":
        return {"type": "error", "error": {"type": kind, "message": message}}
    return {"error": {"type": kind, "message": message, "code": kind}}


def _error(client: str, status: int, message: str, **headers):
    return JSONResponse(
        _error_data(client, status, message), status, headers={**_HEADERS, **headers}
    )


def _token(request: Request, client: str) -> str:
    values = request.headers.getlist("x-api-key") + request.headers.getlist("x-goog-api-key")
    for header in request.headers.getlist("authorization"):
        scheme, _, token = header.partition(" ")
        if scheme.lower() != "bearer":
            return ""
        values.append(token.strip())
    if client == "gemini":
        values.extend(request.query_params.getlist("key"))
    return values[0] if values and len(set(values)) == 1 and values[0].isascii() else ""


def _scope(config: dict, token: str) -> str | None:
    if not token:
        return None
    scope = None
    for key in config["keys"]:
        if secrets.compare_digest(token, key["token"]):
            scope = key["routeId"]
    return scope


def _digest(*fields: str) -> bytes:
    return hashlib.sha256(json.dumps(fields).encode()).digest()


def _target_identity(provider: dict, model: str) -> bytes:
    return _digest(provider["id"], provider["baseUrl"], provider["apiKey"], model)


def _url(provider: dict, model: str, operation: str) -> str:
    base = httpx.URL(provider["baseUrl"].rstrip("/"))
    if (
        base.scheme not in ("http", "https")
        or not base.host
        or base.userinfo
        or base.query
        or base.fragment
    ):
        raise ValueError("Invalid provider URL")
    protocol = provider["protocol"]
    prefix = str(base).rstrip("/")
    if protocol == "gemini":
        if not base.path.endswith(("/v1", "/v1beta", "/v1alpha")):
            prefix += "/v1beta"
        suffix = f"models/{quote(model.removeprefix('models/'), safe='')}:{operation}"
        if operation == "streamGenerateContent":
            suffix += "?alt=sse"
        return prefix + "/" + suffix
    if base.path == "/" or (protocol == "anthropic" and not base.path.endswith("/v1")):
        prefix += "/v1"
    return prefix + "/" + _SUFFIX[protocol] + operation


def _outgoing(
    request: Request,
    client: str,
    operation: str,
    provider: dict,
    model: str,
    body: dict,
    bridge: Bridge,
):
    protocol = provider["protocol"]
    api_key = provider["apiKey"]
    headers = {"accept-encoding": "identity", "accept": "application/json, text/event-stream"}
    url = _url(provider, model, operation)
    if protocol == "gemini":
        if api_key:
            headers["x-goog-api-key"] = api_key
        data = {**body}
        data.pop("model", None)
        if "generateContentRequest" in data:
            data["generateContentRequest"] = {
                **data["generateContentRequest"],
                "model": "models/" + model.removeprefix("models/"),
            }
    else:
        data = bridge.request(body, model)
        if protocol == "anthropic":
            headers["anthropic-version"] = "2023-06-01"
            if api_key:
                headers["x-api-key"] = api_key
            if client == "anthropic":
                if request.query_params.get("beta") == "true":
                    url += "?beta=true"
                for name in ("anthropic-beta", "anthropic-version"):
                    value = request.headers.get(name, "")
                    if re.fullmatch("[A-Za-z0-9,._ -]{1,2048}", value):
                        headers[name] = value
        elif api_key:
            headers["authorization"] = "Bearer " + api_key
    # Construct the request directly. build_request() would merge cookies from
    # earlier calls, possibly across unrelated tenants on the same host.
    return httpx.Request("POST", url, headers=headers, json=data)


async def _json(chunks, limit: int) -> dict:
    raw = bytearray()
    async for chunk in chunks:
        if len(raw) + len(chunk) > limit:
            raise BufferError
        raw.extend(chunk)
    value = json.loads(raw)
    if not isinstance(value, dict):
        raise TypeError("Expected an object")
    return value


async def _lines(response: httpx.Response):
    """SSE lines are delimited by CR/LF only, not U+2028 inside JSON strings."""
    pending = bytearray()
    total = 0
    last_cr = False
    async for chunk in response.aiter_bytes():
        total += len(chunk)
        if total > _REPLY_LIMIT:
            raise BufferError
        if not chunk:
            continue
        start = int(last_cr and chunk.startswith(b"\n"))
        for sep in _LINE_BREAK.finditer(chunk, start):
            pending.extend(chunk[start : sep.start()])
            yield pending.decode()
            pending.clear()
            start = sep.end()
        pending.extend(chunk[start:])
        last_cr = chunk.endswith(b"\r")
    if pending:
        yield pending.decode()


async def _sse(response: httpx.Response):
    """Parse fields across arbitrary HTTP chunks and CRLF boundaries."""
    name = ""
    data = []
    async for line in _lines(response):
        if not line:
            if data:
                yield name, "\n".join(data)
            name, data = "", []
            continue
        field, _, value = line.partition(":")
        if field == "event":
            name = value.removeprefix(" ")
        if field == "data":
            data.append(value.removeprefix(" "))
    if data:
        yield name, "\n".join(data)


async def _stream(
    response: httpx.Response,
    bridge: Bridge,
    alias: str,
    usage: Usage,
    include_usage: bool,
    remember,
):
    native = bridge.client == bridge.upstream
    reply = None if native else Reply(bridge.client, alias, bridge.custom, usage)
    seen = finished = False
    async for name, data in _sse(response):
        if data == "[DONE]":
            if native and seen:
                yield event(name, data)
            finished = seen
            break
        obj = json.loads(data)
        if (
            not isinstance(obj, dict)
            or obj.get("error")
            or obj.get("type") in ("error", "response.failed")
            or name == "error"
        ):
            raise ValueError("Upstream stream error")
        usage.read(obj)
        if reply is not None:
            if not seen:
                for initial in reply.start():
                    yield initial
            for chunk in reply.feed(bridge.upstream, obj):
                yield chunk
        else:
            if obj.get("type") in ("response.completed", "response.incomplete"):
                remember(obj.get("response") or {})
            yield event(name, data)
        seen = True
        if obj.get("type") in ("message_stop", "response.completed", "response.incomplete"):
            finished = True
            break
        if bridge.upstream == "chat" and any(
            x.get("finish_reason") for x in obj.get("choices", [])
        ):
            finished = True
        if bridge.upstream == "gemini" and (
            obj.get("promptFeedback")
            or any(x.get("finishReason") for x in obj.get("candidates", []))
        ):
            finished = True
    if not finished:
        raise ValueError("Truncated stream")
    if reply is not None:
        for chunk in reply.finish(include_usage=include_usage):
            yield chunk


class _ForwardStream(StreamingResponse):
    """Close upstream even if the caller disconnects before the first yield."""

    def __init__(
        self,
        chunks,
        response: httpx.Response,
        finish: Callable[[int], None],
        alive: Callable[[], bool],
        client: str,
    ):
        self.upstream = response
        self.finish = finish
        self.outcome = 499

        async def send():
            try:
                async for chunk in chunks:
                    if not alive():
                        return
                    yield chunk
                self.outcome = response.status_code
            except (*_BAD_DATA, httpx.HTTPError, BufferError):
                self.outcome = 502
                payload = _error_data(client, 502, "上游流式响应中断")
                if client == "openai":
                    payload = {
                        "type": "error",
                        "code": "server_error",
                        "message": "上游流式响应中断",
                    }
                yield event("" if client == "chat" else "error", payload)

        super().__init__(
            send(), media_type="text/event-stream", headers={**_HEADERS, "X-Accel-Buffering": "no"}
        )

    async def __call__(self, scope, receive, send):
        try:
            await super().__call__(scope, receive, send)
        finally:
            self.finish(self.outcome)
            await self.upstream.aclose()


class Gateway:
    def __init__(
        self,
        get_config: Callable[[], dict | None],
        *,
        transport: httpx.AsyncBaseTransport | None = None,
    ):
        self.get_config = get_config
        self.http = httpx.AsyncClient(
            trust_env=False,
            follow_redirects=False,
            transport=transport,
            timeout=httpx.Timeout(180, connect=10, pool=10, write=60),
        )
        self.app = FastAPI(openapi_url=None, docs_url=None, redoc_url=None, redirect_slashes=False)
        self.epoch = 0
        self.reset()
        self._install()

    def reset(self):
        self.epoch += 1
        self.requests = self.failures = self.active = 0
        self.input_tokens = self.output_tokens = 0
        self.events = deque(maxlen=100)
        self.cursor = {}
        self.cooldowns = {}
        self.affinity: OrderedDict[bytes, bytes] = OrderedDict()
        self.http.cookies.clear()

    async def close(self):
        self.reset()
        await self.http.aclose()

    def stats(self) -> dict:
        now = time.monotonic()
        return {
            "requests": self.requests,
            "failures": self.failures,
            "active": self.active,
            "inputTokens": self.input_tokens,
            "outputTokens": self.output_tokens,
            "events": list(self.events),
            "cooldowns": [
                {"providerId": provider_id, "model": model, "seconds": math.ceil(until - now)}
                for (provider_id, model), until in self.cooldowns.items()
                if until > now
            ],
        }

    def _install(self):
        @self.app.get("/v1/models")
        @self.app.get("/v1beta/models")
        async def models(request: Request):
            client = "gemini" if request.url.path.startswith("/v1beta") else "openai"
            config = self.get_config()
            if config is None:
                return _error(client, 503, "保险库已锁定")
            scope = _scope(config, _token(request, client))
            if not scope:
                return _error(client, 401, "网关密钥无效")
            providers = {p["id"]: p["protocol"] for p in config["providers"]}
            names = [
                route["name"]
                for route in config["routes"]
                if scope in ("*", route["id"])
                and any(
                    (providers.get(t["providerId"]) == "gemini") == (client == "gemini")
                    for t in route["targets"]
                )
            ]
            if client == "gemini":
                result = {
                    "models": [
                        {
                            "name": "models/" + name,
                            "displayName": name,
                            "supportedGenerationMethods": sorted(_GEMINI_OPS),
                        }
                        for name in names
                    ]
                }
            else:
                result = {
                    "object": "list",
                    "data": [
                        {"id": name, "object": "model", "created": 0, "owned_by": "relay"}
                        for name in names
                    ],
                }
            return JSONResponse(result, headers=_HEADERS)

        @self.app.post("/v1/messages")
        @self.app.post("/v1/messages/count_tokens")
        async def messages(request: Request):
            return await self._handle(
                request, "anthropic", request.url.path.removeprefix("/v1/messages")
            )

        @self.app.post("/v1/responses")
        @self.app.post("/v1/responses/compact")
        @self.app.post("/v1/responses/input_tokens")
        async def responses(request: Request):
            return await self._handle(
                request, "openai", request.url.path.removeprefix("/v1/responses")
            )

        @self.app.post("/v1/chat/completions")
        async def chat(request: Request):
            return await self._handle(request, "chat")

        @self.app.post("/v1beta/models/{model:path}")
        @self.app.post("/v1/models/{model:path}")
        async def gemini(request: Request, model: str):
            alias, _, operation = model.rpartition(":")
            if not alias or operation not in _GEMINI_OPS:
                return _error("gemini", 404, "不支持的 Gemini 操作")
            return await self._handle(request, "gemini", operation, alias)

    async def _handle(self, request: Request, client: str, operation: str = "", alias: str = ""):
        epoch = self.epoch
        token = _token(request, client)
        config = self.get_config()
        if config is None:
            return _error(client, 503, "保险库已锁定")
        if not _scope(config, token):
            return _error(client, 401, "网关密钥无效")
        del config
        try:
            body = await _json(request.stream(), _REQUEST_LIMIT)
            alias = alias or body.get("model", "")
            if not isinstance(alias, str) or not isinstance(body.get("stream", False), bool):
                raise TypeError
        except BufferError:
            return _error(client, 413, "请求体超过 32 MiB")
        except _BAD_DATA:
            return _error(client, 400, "请求格式无效")
        # A slow body upload must not retain access after revocation or lock.
        config = self.get_config()
        if config is None or epoch != self.epoch:
            return _error(client, 503, "保险库已锁定")
        scope = _scope(config, token)
        if not scope:
            return _error(client, 401, "网关密钥无效")
        if scope == "*":
            by_name = {r["name"]: r for r in config["routes"]}
            route = by_name.get(alias) or by_name.get(alias.removeprefix("group/"))
        else:
            route = next((r for r in config["routes"] if r["id"] == scope), None)
        if not route:
            return _error(client, 404, "找不到路由组")
        providers = {p["id"]: p for p in config["providers"]}
        allowed = []
        for target in route["targets"]:
            provider = providers.get(target["providerId"])
            if not provider:
                continue
            if (client == "gemini") != (provider["protocol"] == "gemini"):
                continue
            if operation and provider["protocol"] != client:
                continue
            allowed.append((provider, target["model"]))
        del config
        if not allowed:
            return _error(client, 400, "此操作需要路由组内有兼容协议的上游")
        if client == "openai" and (previous := body.get("previous_response_id")):
            if not isinstance(previous, str) or len(previous) > 512:
                return _error(client, 400, "previous_response_id 无效")
            # A previous_response_id is meaningful to one upstream account.
            # Never replay it through a fallback or round-robin target.
            native = [(p, m) for p, m in allowed if p["protocol"] == "openai"]
            if not native:
                return _error(client, 400, "previous_response_id 需要原生 Responses 上游")
            pinned = self.affinity.get(_digest(token, previous))
            if pinned is not None:
                native = [(p, m) for p, m in native if _target_identity(p, m) == pinned]
            if len(native) != 1:
                return _error(client, 409, "无法确定原会话的上游，请改用完整对话历史")
            allowed = native
        elif route["strategy"] == "round_robin":
            key = (route["id"], client, operation)
            start = self.cursor.get(key, 0) % len(allowed)
            self.cursor[key] = start + 1
            allowed = allowed[start:] + allowed[:start]
        self.requests += 1
        self.active += 1
        streaming = False
        success = False
        try:
            result = await self._forward(
                request,
                client,
                operation,
                alias or route["name"],
                body,
                route,
                allowed,
                epoch,
                token,
            )
            streaming = isinstance(result, _ForwardStream)
            success = result.status_code < 400
            return result
        finally:
            if not streaming and self.epoch == epoch:
                self.active -= 1
                self.failures += int(not success)

    def _record(self, attempt: _Attempt, status: int, delay: int = 0):
        self.events.appendleft(
            {
                "time": datetime.now(UTC).isoformat(),
                "route": attempt.route,
                "provider": attempt.provider["name"],
                "model": attempt.model,
                "status": status,
                "latencyMs": round((time.monotonic() - attempt.start) * 1000),
            }
        )
        self.input_tokens += attempt.usage.prompt
        self.output_tokens += attempt.usage.output
        if delay:
            self.cooldowns[(attempt.provider["id"], attempt.model)] = time.monotonic() + delay

    def _remember(self, attempt: _Attempt, record: dict):
        if self.epoch != attempt.epoch or attempt.provider["protocol"] != "openai":
            return
        response_id = record.get("id")
        if isinstance(response_id, str) and 0 < len(response_id) <= 512:
            key = _digest(attempt.token, response_id)
            self.affinity[key] = _target_identity(attempt.provider, attempt.model)
            self.affinity.move_to_end(key)
            if len(self.affinity) > 1024:
                self.affinity.popitem(last=False)

    async def _stream_result(self, response, bridge, alias, include_usage, attempt: _Attempt):
        chunks = _stream(
            response, bridge, alias, attempt.usage, include_usage, partial(self._remember, attempt)
        )
        # The first frame may carry an upstream error despite a 200 status.
        # Retry only before committing any response bytes to the caller.
        first = await anext(chunks)

        async def content():
            yield first
            async for chunk in chunks:
                yield chunk

        def finish(outcome: int):
            if self.epoch == attempt.epoch:
                self.active -= 1
                self.failures += int(outcome >= 400)
                self._record(attempt, outcome, 5 if outcome == 502 else 0)

        return _ForwardStream(
            content(), response, finish, lambda: self.epoch == attempt.epoch, bridge.client
        )

    async def _forward(self, request, client, operation, alias, body, route, allowed, epoch, token):
        stream = (
            operation == "streamGenerateContent"
            if client == "gemini"
            else body.get("stream", False)
        )
        status = 0
        waits = []
        incompatible = False
        for provider, model in allowed:
            if self.epoch != epoch or not _scope(self.get_config() or {"keys": []}, token):
                return _error(client, 401, "网关已锁定或密钥已撤销")
            remaining = self.cooldowns.get((provider["id"], model), 0) - time.monotonic()
            if remaining > 0:
                waits.append(math.ceil(remaining))
                continue
            bridge = Bridge(client, provider["protocol"])
            try:
                outgoing = _outgoing(request, client, operation, provider, model, body, bridge)
                include_usage = bool((body.get("stream_options") or {}).get("include_usage"))
            except (*_BAD_DATA, httpx.InvalidURL):
                incompatible = True
                continue
            attempt = _Attempt(route["name"], provider, model, epoch, token)
            response = None
            handed_off = False
            delay = 0
            try:
                response = await self.http.send(outgoing, stream=True)
                self.http.cookies.clear()
                if self.epoch != epoch:
                    return _error(client, 503, "保险库已锁定")
                status = response.status_code
                if response.is_success:
                    if stream:
                        result = await self._stream_result(
                            response,
                            bridge,
                            alias,
                            include_usage,
                            attempt,
                        )
                        handed_off = True
                        return result
                    data = await _json(response.aiter_bytes(), _REPLY_LIMIT)
                    if data.get("error"):
                        raise ValueError("Upstream error")
                    attempt.usage.read(data)
                    if client != provider["protocol"]:
                        data = Reply(client, alias, bridge.custom, attempt.usage).read(
                            provider["protocol"], data
                        )
                    result = JSONResponse(data, status, headers=_HEADERS)
                    if self.epoch != epoch:
                        return _error(client, 503, "保险库已锁定")
                    if client == "openai":
                        self._remember(attempt, data)
                    self._record(attempt, status)
                    return result
                if status in (401, 402, 403, 404, 408, 409, 429) or status >= 500:
                    retry = response.headers.get("retry-after", "")
                    delay = (
                        min(300, max(1, int(retry)))
                        if re.fullmatch(r"[0-9]{1,9}", retry)
                        else (30 if status < 500 else 10)
                    )
                elif status < 400:
                    status, delay = 502, 10
            except httpx.TimeoutException:
                status, delay = 504, 5
            except (*_BAD_DATA, httpx.HTTPError, BufferError, StopAsyncIteration):
                status, delay = 502, 5
            finally:
                if response is not None and not handed_off:
                    await response.aclose()
            if self.epoch != epoch:
                return _error(client, 503, "保险库已锁定")
            self._record(attempt, status, delay)
            if not delay:
                return _error(client, status, f"上游拒绝请求（HTTP {status}），请检查模型参数")
            waits.append(delay)
        if not status and incompatible:
            return _error(client, 400, "无法转换此请求，请检查格式或使用原生协议路由")
        if not status:
            return _error(
                client, 503, "路由组正在冷却，请稍后重试", **{"Retry-After": str(min(waits))}
            )
        code = status if status in (429, 503, 504) else 502
        return _error(
            client,
            code,
            f"没有可用上游，最后一次响应为 HTTP {status}",
            **{"Retry-After": str(min(waits))},
        )
