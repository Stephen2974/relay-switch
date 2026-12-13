"""Loopback-only web control plane. It is never routed through the SSH tunnel."""

import copy
import mimetypes
import time
from pathlib import Path
from typing import Literal
from uuid import uuid4

from fastapi import APIRouter, Depends, FastAPI, HTTPException, Request, Response
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastapi.staticfiles import StaticFiles
from pydantic import BaseModel, Field

from . import catalog, profiles, remote
from .service import Relay
from .vault import VaultError

OK = {"ok": True}


class Unlock(BaseModel):
    password: str = Field(min_length=8, max_length=1024)


class Tunnel(catalog.Identified):
    enabled: bool


class Preview(BaseModel):
    serverId: str
    profileId: str


class Deploy(BaseModel):
    previewId: str


class Recover(BaseModel):
    discard: bool = False


def build_api(service: Relay, port: int, assets: Path | None = None) -> FastAPI:
    app = FastAPI(docs_url=None, redoc_url=None, openapi_url=None)
    address = f"127.0.0.1:{port}"
    cookie_name = f"relay-browser-{port}"
    attempts = []

    def valid(req):
        return service.valid(req.headers.get("x-relay-session"), req.cookies.get(cookie_name))

    @app.middleware("http")
    async def protect(req: Request, call_next):
        headers = req.headers
        if (
            headers.get("host") != address
            or headers.get("origin", "http://" + address) != "http://" + address
            or headers.get("sec-fetch-site") == "cross-site"
        ):
            return JSONResponse({"detail": "仅允许本机同源访问。"}, 403)
        if req.method == "POST":
            if (
                headers.get("x-relay") != "1"
                or headers.get("content-type", "").split(";")[0].strip() != "application/json"
            ):
                return JSONResponse({"detail": "请求来源或格式无效。"}, 403)
            length = headers.get("content-length", "")
            if not length.isdigit() or len(length) > 8 or int(length) > 4 * 1024 * 1024:
                return JSONResponse({"detail": "请求超过限制或缺少长度。"}, 413)
        try:
            response = await call_next(req)
        except Exception:  # noqa: BLE001 - final redaction boundary
            # Never print request bodies, tracebacks containing input, or SSH details.
            response = JSONResponse(
                {"detail": "处理失败，请检查配置格式、数据目录或重新解锁。"}, 500
            )
        response.headers.update(
            {
                "Cache-Control": "no-store",
                "X-Content-Type-Options": "nosniff",
                "X-Frame-Options": "DENY",
                "Referrer-Policy": "no-referrer",
                "Content-Security-Policy": (
                    "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; "
                    "frame-ancestors 'none'; form-action 'self'; base-uri 'none'; object-src 'none'"
                ),
            }
        )
        return response

    @app.exception_handler(RequestValidationError)
    async def validation(req, exc):
        return JSONResponse(
            {"detail": "请检查必填项、地址、端口、模型名及字段长度。密码至少 8 位。"}, 422
        )

    @app.exception_handler(remote.RemoteError)
    @app.exception_handler(VaultError)
    @app.exception_handler(profiles.ConfigError)
    async def operational(req, exc):
        return JSONResponse(
            {"detail": str(exc)}, 409 if isinstance(exc, remote.RemoteError) else 400
        )

    @app.get("/api/state")
    async def state(request: Request):
        return service.state(valid(request))

    @app.post("/api/unlock")
    async def unlock(payload: Unlock, request: Request, response: Response):
        async with service.mutex:
            now = time.monotonic()
            attempts[:] = [t for t in attempts if t > now - 30]
            if len(attempts) >= 6:
                raise HTTPException(429, "尝试次数过多，请在 30 秒后重试。")
            try:
                session, cookie = await service.unlock(
                    payload.password, request.cookies.get(cookie_name)
                )
            except VaultError as exc:
                attempts.append(now)
                raise HTTPException(401, str(exc)) from None
            attempts.clear()
            response.set_cookie(cookie_name, cookie, httponly=True, samesite="strict", path="/api")
            return {"ok": True, "session": session}

    async def authorize(request: Request):
        async with service.mutex:
            if not valid(request):
                raise HTTPException(401, "请重新解锁保险库。")
            if service.data["pending"] and request.url.path not in (
                "/api/recover",
                "/api/lock",
                "/api/servers/save",
                "/api/servers/check",
            ):
                raise HTTPException(409, "请先处理中断的部署。")
            yield

    api = APIRouter(prefix="/api", dependencies=[Depends(authorize)])

    @api.post("/lock")
    async def lock(response: Response):
        await service.lock()
        response.delete_cookie(cookie_name, path="/api")
        return OK

    @api.post("/servers/probe")
    async def probe(payload: catalog.Probe):
        return {"fingerprint": await remote.probe(payload.model_dump())}

    @api.post("/servers/check")
    async def check(payload: catalog.Identified):
        service.checked.discard(payload.id)
        await remote.check(catalog.find(service.data, "servers", payload.id))
        service.checked.add(payload.id)
        return OK

    @api.post("/servers/tunnel")
    async def tunnel(payload: Tunnel):
        await service.tunnel(payload.id, payload.enabled)
        return OK

    @api.post("/servers/save")
    async def server(payload: catalog.Server):
        return await service.save("servers", payload)

    @api.post("/providers/save")
    async def provider(payload: catalog.Provider):
        return await service.save("providers", payload)

    @api.post("/profiles/save")
    async def profile(payload: catalog.Profile):
        return await service.save("profiles", payload)

    @api.post("/routes/save")
    async def route(payload: catalog.Route):
        return await service.save("routes", payload)

    @api.post("/profiles/read")
    async def read_profile(payload: catalog.Identified):
        item = catalog.find(service.data, "profiles", payload.id)
        return {k: item[k] for k in ("config", "authConfig")}

    @api.post("/keys/create")
    async def key(payload: catalog.Key):
        data = copy.deepcopy(service.data)
        row = dict(
            payload.model_dump(), id=uuid4().hex, token=catalog.token(), created=catalog.timestamp()
        )
        data["keys"].append(row)
        catalog.validate_links(data)
        service.commit(data)
        return {"token": row["token"]}

    @api.post("/{section}/delete")
    async def remove(
        section: Literal["servers", "profiles", "providers", "routes", "keys"],
        payload: catalog.Identified,
    ):
        await service.delete(section, payload.id)
        return OK

    @api.post("/preview")
    async def preview(payload: Preview):
        return await service.preview(payload.serverId, payload.profileId)

    @api.post("/deploy")
    async def deploy(payload: Deploy):
        await service.deploy(payload.previewId)
        return OK

    @api.post("/rollback")
    async def rollback(payload: catalog.Identified):
        await service.rollback(payload.id)
        return OK

    @api.post("/recover")
    async def recover(payload: Recover):
        await service.recover(payload.discard)
        return OK

    app.include_router(api)
    if assets:
        # Windows registry associations can map SVG to image/svg or JS to text/plain.
        for ext, mime in (
            (".svg", "image/svg+xml"),
            (".js", "text/javascript"),
            (".css", "text/css"),
        ):
            mimetypes.add_type(mime, ext)
        app.mount("/", StaticFiles(directory=assets, html=True))
    return app
