"""Validated catalog edits. No arbitrary paths or shell commands are accepted."""

import re
import secrets
from datetime import UTC, datetime
from typing import Annotated, Literal
from urllib.parse import urlsplit
from uuid import uuid4

from fastapi import HTTPException
from pydantic import BaseModel, Field, StringConstraints

from . import profiles

Name = Annotated[
    str,
    StringConstraints(
        strip_whitespace=True, min_length=1, max_length=80, pattern=r"^[^\x00-\x1f\x7f]+$"
    ),
]
Model = Annotated[
    str, StringConstraints(strip_whitespace=True, max_length=200, pattern=r"^[A-Za-z0-9_.:/@+-]+$")
]
Port = Annotated[int, Field(ge=1, le=65535)]


class Identified(BaseModel):
    id: str = ""


class Probe(BaseModel):
    host: Annotated[
        str,
        StringConstraints(
            strip_whitespace=True, min_length=1, max_length=253, pattern=r"^[a-zA-Z0-9._:-]+$"
        ),
    ]
    port: Port = 22


class Server(Probe, Identified):
    name: Name
    auth: Literal["agent", "key", "password"]
    username: Name
    password: str = Field(default="", max_length=4096)
    keyPath: str = Field(default="", max_length=1024)
    passphrase: str = Field(default="", max_length=4096)
    fingerprint: str = Field(pattern=r"^SHA256:[a-zA-Z0-9+/]{43}$")
    tunnelPort: Port = 17431


class Provider(Identified):
    name: Name
    protocol: Literal["openai", "chat", "anthropic", "gemini"]
    baseUrl: str = Field(max_length=1024)
    apiKey: str = Field(default="", max_length=8192)


class Target(BaseModel):
    providerId: str
    model: Model


class Route(Identified):
    name: str = Field(pattern=r"^[a-zA-Z0-9._-]{1,64}$")
    strategy: Literal["priority", "round_robin"]
    targets: list[Target] = Field(min_length=1, max_length=32)


class Profile(Identified):
    name: Name
    agent: Literal["claude", "codex", "gemini", "opencode"]
    mode: Literal["custom", "direct", "gateway"]
    providerId: str = ""
    model: Model | Literal[""] = ""
    routeId: str = ""
    config: str | None = None
    authConfig: str | None = None


class Key(BaseModel):
    label: Name
    routeId: str


def timestamp():
    return datetime.now(UTC).isoformat(timespec="seconds")


def token():
    return "rly-" + secrets.token_urlsafe(36)


def find(data, section, ref):
    for row in data[section]:
        if row["id"] == ref:
            return row
    raise HTTPException(404, "找不到关联的数据，请刷新后重试。")


def bindings(data, server):
    """Walk the active stack only. Already undone deployments are historical."""
    events = {h["id"]: h for h in data["history"] if h["serverId"] == server["id"]}
    for agent, binding in server["bindings"].items():
        while binding:
            yield agent, binding
            binding = events.get(binding["deploymentId"], {}).get("previous")


def _server(row, old, data):
    if row["tunnelPort"] < 1024:
        raise HTTPException(400, "请为反向隧道选择 1024 以上的端口。")
    identity = ("host", "port", "username", "fingerprint")
    changed = any(row[k] != old.get(k) for k in identity)
    if changed and old.get("deployed"):
        raise HTTPException(409, "此服务器已部署过配置，请新增服务器以免将备份恢复至另一台主机。")
    if (
        old
        and row["tunnelPort"] != old.get("tunnelPort")
        and any(item.get("key") for _, item in bindings(data, old))
    ):
        raise HTTPException(409, "请先回滚使用网关的配置，再更换隧道端口。")
    if row["auth"] == "password":
        if not changed and not row["password"]:
            row["password"] = old.get("password", "")
        if not row["password"]:
            raise HTTPException(400, "请输入 SSH 密码。修改主机或用户后必须重新填写。")
    else:
        row["password"] = ""
    if row["auth"] == "key":
        if not row["keyPath"].strip() or row["keyPath"].startswith(("\\\\", "//")):
            raise HTTPException(400, "请提供本机上的私钥路径。")
        if not row["passphrase"] and row["keyPath"] == old.get("keyPath"):
            row["passphrase"] = old.get("passphrase", "")
    else:
        row["keyPath"] = row["passphrase"] = ""
    row["bindings"] = old.get("bindings", {})
    row["deployed"] = old.get("deployed", False)
    row["enabled"] = False


def _provider(row, old):
    raw = row["baseUrl"].strip().rstrip("/")
    try:
        url = urlsplit(raw)
        if (
            not url.hostname
            or url.port == 0
            or url.username is not None
            or url.query
            or url.fragment
            or re.search(r"[\s\\?#\x00-\x1f]", raw)
        ):
            raise ValueError()
        if url.scheme != "https" and not (
            url.scheme == "http" and url.hostname in ("127.0.0.1", "localhost", "::1")
        ):
            raise ValueError()
    except ValueError:
        raise HTTPException(
            400, "请输入 HTTPS API 根地址，不带账号、参数或片段。本机回环地址可使用 HTTP。"
        ) from None
    row["baseUrl"] = raw
    row["apiKey"] = row["apiKey"].strip()
    if raw == old.get("baseUrl") and not row["apiKey"]:
        row["apiKey"] = old["apiKey"]
    if not re.fullmatch(r"[\x21-\x7e]+", row["apiKey"]):
        raise HTTPException(400, "请填写有效 API Key。更换 API 地址时需要重新输入。")


def _profile(row, old):
    for field in ("config", "authConfig"):
        if row[field] is None:
            row[field] = old.get(field, "") if old.get("agent") == row["agent"] else ""
    if row["mode"] != "direct":
        row["providerId"] = row["model"] = ""
    if row["mode"] != "gateway":
        row["routeId"] = ""
    profiles.validate(row)


def validate_links(data):
    gemini_routes = {}
    for route in data["routes"]:
        families = set()
        for t in route["targets"]:
            p = find(data, "providers", t["providerId"])
            families.add(p["protocol"] == "gemini")
            if p["protocol"] == "gemini" and not re.fullmatch(r"[\w.-]+", t["model"]):
                raise HTTPException(400, "Gemini 模型名请填写短名称，无需 models/ 前缀。")
        if len(families) > 1:
            raise HTTPException(409, "Gemini 原生路由不能混用其他协议的目标。")
        gemini_routes[route["id"]] = families.pop()
    for item in data["profiles"]:
        if item["mode"] == "direct":
            p = find(data, "providers", item["providerId"])
            if profiles.PROTOCOLS[item["agent"]] != p["protocol"] or not item["model"]:
                raise HTTPException(409, "直连模式需要同协议的供应商和模型名称。")
        if item["mode"] == "gateway" and gemini_routes.get(item["routeId"]) != (
            item["agent"] == "gemini"
        ):
            raise HTTPException(409, "请选择与目标 Agent 兼容的网关路由。")
    for k in data["keys"]:
        if k["routeId"] != "*":
            find(data, "routes", k["routeId"])
    for server in data["servers"]:
        for agent, binding in bindings(data, server):
            key = binding.get("key")
            if key and gemini_routes.get(key["routeId"]) != (agent == "gemini"):
                raise HTTPException(409, "当前部署依赖此路由，请先恢复该配置。")


def save(data, section, payload):
    row = payload.model_dump()
    old = find(data, section, row["id"]) if row["id"] else {}
    if any(
        r["id"] != row["id"] and r["name"].casefold() == row["name"].casefold()
        for r in data[section]
    ):
        raise HTTPException(409, "名称已经存在，请换一个名称。")
    if section == "servers":
        if data["pending"] and (
            not old
            or data["pending"]["serverId"] != row["id"]
            or any(
                row[k] != old[k]
                for k in ("host", "port", "username", "fingerprint", "tunnelPort", "name")
            )
        ):
            raise HTTPException(409, "恢复期间只能更新目标服务器的 SSH 认证方式和凭据。")
        _server(row, old, data)
        if any(
            r["id"] != row["id"]
            and all(r[k] == row[k] for k in ("host", "username", "port", "fingerprint"))
            for r in data[section]
        ):
            raise HTTPException(409, "这个 SSH 账号已经添加。")
    if section == "providers":
        _provider(row, old)
    if section == "profiles":
        if old.get("agent", row["agent"]) != row["agent"] and any(
            b["profileId"] == row["id"] for s in data["servers"] for _, b in bindings(data, s)
        ):
            raise HTTPException(409, "此配置已部署，切换 Agent 请新建配置。")
        _profile(row, old)
    if old:
        data[section][data[section].index(old)] = row
    else:
        row["id"] = uuid4().hex
        data[section].append(row)
    validate_links(data)
    return row


def remove(data, section, ref):
    row = find(data, section, ref)
    if section == "profiles" and any(
        b["profileId"] == ref for s in data["servers"] for _, b in bindings(data, s)
    ):
        raise HTTPException(409, "当前部署或回滚记录仍依赖此配置，请先回滚。")
    if section == "servers":
        data["history"] = [h for h in data["history"] if h["serverId"] != ref]
    data[section].remove(row)
    try:
        validate_links(data)
    except HTTPException:
        raise HTTPException(409, "配置、路由或密钥仍在引用此项，请先移除引用。") from None
