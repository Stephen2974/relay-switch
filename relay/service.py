"""Deployment orchestration, scoped credentials, and the encrypted recovery journal."""

import asyncio
import copy
import secrets
import time
from pathlib import Path
from uuid import uuid4

from fastapi import HTTPException

from . import catalog, profiles, remote
from .gateway import Gateway
from .vault import Vault, empty_state


def _public(row, *hidden):
    return {k: v for k, v in row.items() if k not in hidden}


def _connection(server):
    return _public(server, "bindings", "enabled", "deployed")


def _active(server):
    return {agent: binding["profileId"] for agent, binding in server["bindings"].items()}


def _rollback_allowed(data, entry):
    return any(
        s["id"] == entry["serverId"]
        and s["bindings"].get(entry["agent"], {}).get("deploymentId") == entry["id"]
        for s in data["servers"]
    )


class Relay:
    """Management mutations are serialized by the API. Gateway reads use snapshots."""

    def __init__(self, directory: Path, gateway_port: int):
        self.vault = Vault(directory / "relay.vault")
        self.mutex = asyncio.Lock()
        self.port = gateway_port
        self.tunnels = remote.TunnelManager(gateway_port)
        self.gateway = Gateway(self.gateway_config)
        self.sessions: dict[str, str] = {}
        self.checked: set[str] = set()
        self.previews: dict[str, dict] = {}
        self._restores: dict[str, asyncio.Task] = {}

    @property
    def data(self):
        if self.vault.data is None:
            raise HTTPException(401, "请重新解锁保险库。")
        return self.vault.data

    def gateway_config(self):
        d = self.vault.data
        if d is None:
            return None
        keys = [
            binding["key"]
            for s in d["servers"]
            for binding in s["bindings"].values()
            if binding.get("key")
        ]
        return {"keys": keys + d["keys"], "routes": d["routes"], "providers": d["providers"]}

    def commit(self, data):
        self.vault.commit(data)
        self.previews.clear()

    async def unlock(self, password, cookie):
        was_locked = self.vault.data is None
        await asyncio.to_thread(self.vault.unlock, password)
        if was_locked:
            for s in self.data["servers"]:
                if s["enabled"]:
                    self.restore(s)
        cookie = cookie if cookie in self.sessions.values() else secrets.token_urlsafe(32)
        session = secrets.token_urlsafe(32)
        if len(self.sessions) >= 32:
            self.sessions.pop(next(iter(self.sessions)))
        self.sessions[session] = cookie
        return session, cookie

    def valid(self, session, cookie):
        return bool(
            session
            and cookie
            and cookie.isascii()
            and secrets.compare_digest(self.sessions.get(session, ""), cookie)
        )

    async def lock(self):
        self.sessions.clear()
        self.previews.clear()
        self.checked.clear()
        self.vault.lock()
        self.gateway.reset()
        for task in self._restores.values():
            task.cancel()
        await asyncio.gather(*self._restores.values(), return_exceptions=True)
        self._restores.clear()
        await self.tunnels.close()

    def restore(self, server):
        async def restore_one():
            try:
                await self.tunnels.start(_connection(server))
            except remote.RemoteError:
                # The tunnel status is visible on the servers page.
                return

        self._restores[server["id"]] = asyncio.create_task(restore_one())

    async def stop(self, ref):
        task = self._restores.pop(ref, None)
        if task:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
        await self.tunnels.stop(ref)

    def state(self, authenticated):
        data = self.data if authenticated else empty_state()
        pending = data["pending"]
        return {
            "initialized": self.vault.path.exists(),
            "unlocked": authenticated,
            "gatewayPort": self.port,
            "servers": [
                dict(
                    _public(s, "password", "passphrase", "bindings", "enabled", "deployed"),
                    hasPassword=bool(s["password"]),
                    hasPassphrase=bool(s["passphrase"]),
                    tunnel=self.tunnels.status(s["id"]),
                    active=_active(s),
                    connected=s["id"] in self.checked or self.tunnels.status(s["id"]) == "online",
                )
                for s in data["servers"]
            ],
            "profiles": [
                dict(
                    _public(p, "config", "authConfig"),
                    hasConfig=bool(p["config"]),
                    hasAuthConfig=bool(p["authConfig"]),
                )
                for p in data["profiles"]
            ],
            "providers": [
                dict(_public(p, "apiKey"), hasKey=bool(p["apiKey"])) for p in data["providers"]
            ],
            "keys": [_public(k, "token") for k in data["keys"]],
            "routes": data["routes"],
            "history": [
                dict(
                    _public(h, "before", "after", "previous"),
                    canRollback=_rollback_allowed(data, h),
                )
                for h in data["history"]
            ],
            "pending": {k: pending[k] for k in ("serverName", "profileName", "agent", "paths")}
            if pending
            else None,
            "stats": self.gateway.stats()
            if authenticated
            else {
                "requests": 0,
                "failures": 0,
                "active": 0,
                "inputTokens": 0,
                "outputTokens": 0,
                "events": [],
                "cooldowns": [],
            },
        }

    async def save(self, section, payload):
        data = copy.deepcopy(self.data)
        row = catalog.save(data, section, payload)
        ref = row["id"]
        if section == "servers" and payload.id:
            old = catalog.find(self.data, section, ref)
            row["enabled"] = old["enabled"] and all(
                row[k] == old[k] for k in ("host", "port", "username", "fingerprint")
            )
        self.commit(data)
        if section == "servers":
            self.checked.discard(ref)
            await self.stop(ref)
            if row["enabled"]:
                self.restore(row)
        return {"ok": True, "id": ref}

    async def delete(self, section, ref):
        data = copy.deepcopy(self.data)
        catalog.remove(data, section, ref)
        self.commit(data)
        if section == "servers":
            self.checked.discard(ref)
            await self.stop(ref)

    async def tunnel(self, ref, enabled):
        data = copy.deepcopy(self.data)
        server = catalog.find(data, "servers", ref)
        if enabled:
            await self.tunnels.start(_connection(server))
        else:
            await self.stop(ref)
        server["enabled"] = enabled
        self.commit(data)

    async def preview(self, server_id, profile_id):
        server = catalog.find(self.data, "servers", server_id)
        profile = catalog.find(self.data, "profiles", profile_id)
        agent = profile["agent"]
        self.checked.discard(server_id)
        before = await remote.read_files(_connection(server), profiles.paths_for(profile))
        self.checked.add(server_id)
        key = None
        warnings = []
        base = model = credential = ""
        if profile["mode"] == "gateway":
            route = catalog.find(self.data, "routes", profile["routeId"])
            base = f"http://127.0.0.1:{server['tunnelPort']}"
            model = route["name"]
            # Some Gemini clients validate the model ID before making a request.
            if agent == "gemini":
                model = route["targets"][0]["model"]
            key = {
                "routeId": route["id"],
                "label": f"{server['name']} · {agent}",
                "token": catalog.token(),
            }
            credential = key["token"]
            warnings.append("将启动 SSH 反向隧道。请保持本机 Relay 运行且保险库解锁。")
        elif profile["mode"] == "direct":
            provider = catalog.find(self.data, "providers", profile["providerId"])
            base, model, credential = provider["baseUrl"], profile["model"], provider["apiKey"]
            warnings.append("直连会将供应商 API Key 写入远端文件，请确认你信任此服务器。")
        else:
            warnings.append("自定义文件将完整替换对应文件。请确认来源可信，检查密钥、钩子与命令。")
        if agent == "claude" and profile["mode"] != "custom":
            warnings.append(
                "会替换 Claude 模型档位和认证字段，并移除冲突的 apiKeyHelper 与云平台选择。"
            )
        if agent == "opencode" and profile["mode"] != "custom":
            warnings.append("默认生成 OpenCode V2 设置。已有 provider 字段时沿用 V1 格式。")
        after = profiles.render(profile, before, base, model, credential)
        ref = secrets.token_urlsafe(24)
        now = time.monotonic()
        self.previews = {k: v for k, v in self.previews.items() if v["expires"] > now}
        if len(self.previews) >= 12:
            self.previews.pop(next(iter(self.previews)))
        self.previews[ref] = {
            "serverId": server_id,
            "profileId": profile_id,
            "before": before,
            "after": after,
            "expires": now + 300,
            "key": key,
        }
        return {
            "previewId": ref,
            "warnings": warnings,
            "files": [
                {
                    "path": path,
                    "before": profiles.preview_text(path, value),
                    "after": profiles.preview_text(path, after[path]),
                    "changed": after[path] != value,
                }
                for path, value in before.items()
            ],
        }

    async def deploy(self, preview_id):
        plan = self.previews.pop(preview_id, None)
        if not plan or plan["expires"] <= time.monotonic():
            raise HTTPException(409, "预览已过期或配置有变化，请重新预览。")
        data = copy.deepcopy(self.data)
        server = catalog.find(data, "servers", plan["serverId"])
        profile = catalog.find(data, "profiles", plan["profileId"])
        agent = profile["agent"]
        previous = server["bindings"].get(agent)
        event = {
            "id": uuid4().hex,
            "serverId": server["id"],
            "serverName": server["name"],
            "profileId": profile["id"],
            "profileName": profile["name"],
            "agent": agent,
            "time": catalog.timestamp(),
            "action": "deploy",
            "paths": list(plan["after"]),
            "previous": previous,
            "before": plan["before"],
            "after": plan["after"],
        }
        server["bindings"][agent] = {
            "profileId": profile["id"],
            "deploymentId": event["id"],
            "key": plan["key"],
        }
        server["deployed"] = True
        await self._apply(data, server, event)

    async def rollback(self, ref):
        data = copy.deepcopy(self.data)
        original = catalog.find(data, "history", ref)
        if not _rollback_allowed(data, original):
            raise HTTPException(409, "只能回滚该服务器上此 Agent 最近一次生效的部署。")
        server = catalog.find(data, "servers", original["serverId"])
        agent = original["agent"]
        previous = original["previous"]
        if previous:
            server["bindings"][agent] = previous
        else:
            server["bindings"].pop(agent)
        catalog.validate_links(data)
        event = dict(
            original,
            id=uuid4().hex,
            time=catalog.timestamp(),
            action="rollback",
            before=original["after"],
            after=original["before"],
            previous=None,
        )
        await self._apply(data, server, event)

    async def _apply(self, data, server, event):
        """Journal the old bytes first. Only activate a new key after a verified write."""
        ref = server["id"]
        conn = _connection(server)
        binding = server["bindings"].get(event["agent"], {})
        should_start = bool(binding.get("key"))
        was_enabled = server["enabled"]
        if should_start:
            await self.tunnels.start(conn)
            server["enabled"] = True
        elif not any(b.get("key") for b in server["bindings"].values()):
            server["enabled"] = False
        try:
            # Catch pre-existing conflicts before persisting a recovery marker.
            actual = await remote.read_files(conn, event["paths"])
            if actual != event["before"]:
                raise HTTPException(409, "远端配置已变化，未执行覆盖。请先核对远端文件。")
            self.commit(dict(self.data, pending=event))
            try:
                await remote.write_files(conn, event["before"], event["after"])
            except remote.RemoteError as exc:
                try:
                    restored = await remote.read_files(conn, event["paths"])
                except remote.RemoteError:
                    restored = None
                if restored == event["before"]:
                    self.commit(dict(self.data, pending=None))
                else:
                    raise HTTPException(409, "写入中断，已保留加密备份。请检查并恢复。") from exc
                raise
            if event["action"] == "rollback":
                event = _public(event, "before", "after", "previous")
            events = [event, *data["history"]]
            # Keep the most recent 50 actions and the live undo chain of every
            # agent. Activity on one host must never evict another host's backup.
            data["history"] = events
            reachable = {
                b["deploymentId"] for s in data["servers"] for _, b in catalog.bindings(data, s)
            }
            data["history"] = [h for i, h in enumerate(events) if i < 50 or h["id"] in reachable]
            self.commit(data)
            self.checked.add(ref)
        except BaseException:
            if should_start and not was_enabled:
                await self.stop(ref)
            raise
        if was_enabled and not server["enabled"]:
            await self.stop(ref)

    async def recover(self, discard):
        event = self.data["pending"]
        if not event:
            raise HTTPException(409, "当前没有中断的部署。")
        if not discard:
            server = catalog.find(self.data, "servers", event["serverId"])
            conn = _connection(server)
            current = await remote.read_files(conn, event["paths"])
            if any(v not in (event["before"][p], event["after"][p]) for p, v in current.items()):
                raise HTTPException(409, "有文件已被其他程序修改，不能自动覆盖。请先手动核对。")
            await remote.write_files(conn, current, event["before"])
        self.commit(dict(self.data, pending=None))
