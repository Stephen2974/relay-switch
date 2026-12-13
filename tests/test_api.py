"""End-to-end control-plane tests. Only disposable loopback servers are used."""

import asyncio
import tomllib
from contextlib import asynccontextmanager

import httpx
import pytest
from fastapi import FastAPI, Request

from relay import remote
from relay.api import build_api
from relay.cli import bind, listener
from relay.service import Relay
from relay.vault import Vault, VaultError
from tests.ssh_server import free_port, ssh_server

ADMIN = "http://127.0.0.1:17430"
MASTER = "a test vault password"
UPSTREAM = "dummy-test-api-key"


@asynccontextmanager
async def serve(app, port):
    with bind(port) as sock:
        server = listener(app)
        task = asyncio.create_task(server.serve(sockets=[sock]))
        try:
            async with asyncio.timeout(5):
                while not server.started:
                    await asyncio.sleep(0.02)
            yield
        finally:
            server.should_exit = True
            await task


async def post(client, path, expected=200, **payload):
    response = await client.post("/api/" + path, json=payload)
    assert response.status_code == expected, (path, response.text)
    return response.json()


async def login(client):
    result = await post(client, "unlock", password=MASTER)
    client.headers["X-Relay-Session"] = result["session"]


async def state(client):
    return (await client.get("/api/state")).json()


@pytest.fixture
async def environment(tmp_path):
    home = tmp_path / "home"
    home.mkdir()
    service = Relay(tmp_path / "app", free_port())
    app = build_api(service, 17430)
    async with (
        ssh_server(home) as ssh,
        httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app),
            base_url=ADMIN,
            headers={"X-Relay": "1", "Origin": ADMIN},
        ) as client,
    ):
        try:
            yield client, service, ssh, home
        finally:
            await service.lock()
            await service.gateway.close()


async def add_server(client, ssh):
    result = await post(client, "servers/probe", host=ssh["host"], port=ssh["port"])
    assert result["fingerprint"] == ssh["fingerprint"]
    row = await post(client, "servers/save", **dict(ssh, id=""))
    await post(client, "servers/check", id=row["id"])
    return row["id"]


async def create_catalog(client, url):
    provider = await post(
        client, "providers/save", name="Lab", protocol="chat", baseUrl=url, apiKey=UPSTREAM
    )
    route = await post(
        client,
        "routes/save",
        name="coding",
        strategy="priority",
        targets=[{"providerId": provider["id"], "model": "lab-coder"}],
    )
    profile = await post(
        client,
        "profiles/save",
        name="Codex via Relay",
        mode="gateway",
        routeId=route["id"],
        agent="codex",
    )
    return provider["id"], route["id"], profile["id"]


async def test_ssh_to_gateway_to_http_upstream_and_rollback(environment):
    client, relay, ssh, home = environment
    port = free_port()
    upstream = FastAPI()
    received = []

    @upstream.post("/v1/chat/completions")
    async def chat(request: Request):
        received.append((request.headers["authorization"], await request.json()))
        return {
            "id": "chatcmpl-1",
            "object": "chat.completion",
            "model": "lab-coder",
            "choices": [
                {
                    "index": 0,
                    "message": {"role": "assistant", "content": "pong"},
                    "finish_reason": "stop",
                }
            ],
            "usage": {"prompt_tokens": 4, "completion_tokens": 2},
        }

    await login(client)
    sid = await add_server(client, ssh)
    pid, rid, profile = await create_catalog(client, f"http://127.0.0.1:{port}")
    config = home / ".codex/config.toml"
    config.parent.mkdir()
    original = b'# my setup\r\nmodel = "previous"\r\n[extra]\r\nkey = "old-secret"\r\n'
    config.write_bytes(original)
    plan = await post(client, "preview", serverId=sid, profileId=profile)
    assert config.read_bytes() == original
    assert "old-secret" not in str(plan) and "rly-" not in str(plan)
    async with serve(upstream, port), serve(relay.gateway.app, relay.port):
        await post(client, "deploy", previewId=plan["previewId"])
        local = tomllib.loads(config.read_text("utf8"))
        assert local["extra"]["key"] == "old-secret"
        assert UPSTREAM not in str(local)
        settings = local["model_providers"]["relay"]
        auth = {"Authorization": "Bearer " + settings["experimental_bearer_token"]}
        base = settings["base_url"]
        assert base == f"http://127.0.0.1:{ssh['tunnelPort']}/v1"
        async with httpx.AsyncClient(trust_env=False, timeout=5) as agent:
            response = await agent.post(
                base + "/responses", headers=auth, json={"model": "coding", "input": "ping"}
            )
            assert response.status_code == 200, response.text
            assert "pong" in response.text
            assert received[0][0] == "Bearer " + UPSTREAM
            assert received[0][1]["model"] == "lab-coder"
            assert "ping" in str(received[0][1])
            assert (await agent.get(base + "/models")).status_code == 401
            assert (await agent.get(base[:-3] + "/api/state", headers=auth)).status_code == 404
            current = await state(client)
            assert current["stats"]["requests"] == 1
            assert current["servers"][0]["tunnel"] == "online"
            assert current["servers"][0]["active"] == {"codex": profile}
            for secret in (MASTER, ssh["password"], UPSTREAM, "old-secret", "rly-"):
                assert secret not in str(current)
                assert secret.encode() not in relay.vault.path.read_bytes()

            # Route edits go live for an already deployed, scoped token.
            await post(
                client,
                "routes/save",
                id=rid,
                name="coding",
                strategy="round_robin",
                targets=[{"providerId": pid, "model": "fast-coder"}],
            )
            response = await agent.post(
                base + "/responses", headers=auth, json={"model": "ignored", "input": "hello"}
            )
            assert response.status_code == 200
            assert received[-1][1]["model"] == "fast-coder"
            await post(client, "lock")
            assert relay.tunnels.status(sid) == "off"
            assert (
                await agent.get(f"http://127.0.0.1:{relay.port}/v1/models", headers=auth)
            ).status_code == 503
            await login(client)
            async with asyncio.timeout(6):
                while relay.tunnels.status(sid) != "online":
                    await asyncio.sleep(0.05)
            assert (await agent.get(base + "/models", headers=auth)).status_code == 200
            record = current["history"][0]["id"]
            await post(client, "rollback", id=record)
            assert config.read_bytes() == original
            assert relay.tunnels.status(sid) == "off"
            assert (
                await agent.get(f"http://127.0.0.1:{relay.port}/v1/models", headers=auth)
            ).status_code == 401
            await post(client, "rollback", 409, id=record)


async def test_origin_session_and_input_validation(environment):
    client, service, ssh, _ = environment
    assert not (await state(client))["initialized"]
    for headers in (
        {"Origin": "https://foreign.example"},
        {"Host": "evil.example"},
        {"X-Relay": ""},
        {"sec-fetch-site": "cross-site"},
    ):
        result = await client.post("/api/unlock", headers=headers, json={"password": MASTER})
        assert result.status_code == 403
    await post(client, "servers/save", 401)
    await login(client)
    assert (await state(client))["unlocked"]
    client.headers["X-Relay-Session"] = "invalid"
    assert not (await state(client))["unlocked"]
    await post(client, "servers/probe", 401, host="localhost")
    await login(client)
    for url in ("http://example.com", "https://name:pass@example.com", "https://host.co/?secret=1"):
        await post(
            client,
            "providers/save",
            400,
            baseUrl=url,
            name="bad",
            protocol="openai",
            apiKey=UPSTREAM,
        )
    await post(
        client,
        "profiles/save",
        400,
        name="invalid",
        agent="codex",
        mode="custom",
        config="not valid toml",
    )
    invalid = await post(client, "servers/save", 422, **dict(ssh, fingerprint=UPSTREAM))
    assert UPSTREAM not in str(invalid)
    await post(client, "lock")
    await post(client, "unlock", 401, password="wrong-password")
    assert service.vault.data is None
    await login(client)
    client.cookies.clear()
    assert not (await state(client))["unlocked"]


async def test_custom_two_file_recovery_stale_preview_and_rollback(environment, monkeypatch):
    client, service, ssh, home = environment
    await login(client)
    sid = await add_server(client, ssh)
    profile = await post(
        client,
        "profiles/save",
        name="import",
        agent="codex",
        mode="custom",
        config='model = "custom"',
        authConfig='{"OPENAI_API_KEY":"custom-key"}',
    )
    args = {"profileId": profile["id"], "serverId": sid}
    plan = await post(client, "preview", **args)
    assert "custom-key" not in str(plan)
    config = home / ".codex/config.toml"
    auth = home / ".codex/auth.json"
    config.parent.mkdir()
    config.write_bytes(b"# edited")
    await post(client, "deploy", 409, previewId=plan["previewId"])
    assert config.read_bytes() == b"# edited" and not auth.exists()
    assert not service.data["pending"]
    plan = await post(client, "preview", **args)

    async def interrupted(server, before, after):
        config.write_bytes(after[".codex/config.toml"].encode())
        raise remote.RemoteError("network outage")

    with monkeypatch.context() as m:
        m.setattr(remote, "write_files", interrupted)
        await post(client, "deploy", 409, previewId=plan["previewId"])
    assert (await state(client))["pending"]
    await post(client, "lock")
    await login(client)
    await post(client, "preview", 409, **args)
    assert "custom-key" not in str(await state(client))
    config.write_bytes(b"# external conflict")
    await post(client, "recover", 409)
    assert config.read_bytes() == b"# external conflict"
    config.write_bytes(b'model = "custom"')
    await post(client, "recover")
    assert config.read_bytes() == b"# edited"
    plan = await post(client, "preview", **args)
    await post(client, "deploy", previewId=plan["previewId"])
    assert "custom-key" in auth.read_text()
    record = (await state(client))["history"][0]
    await post(client, "rollback", id=record["id"])
    assert config.read_bytes() == b"# edited" and not auth.exists()


async def test_standalone_keys_and_catalog_constraints(environment):
    client, service, _, _ = environment
    await login(client)
    pid, rid, profile = await create_catalog(client, "https://example.org/v1")
    await post(client, "providers/delete", 409, id=pid)
    await post(
        client,
        "providers/save",
        400,
        id=pid,
        baseUrl="https://example.net",
        name="Lab",
        protocol="chat",
    )
    await post(client, "routes/delete", 409, id=rid)
    await post(client, "profiles/delete", id=profile)
    key = await post(client, "keys/create", label="test", routeId=rid)
    await post(client, "routes/delete", 409, id=rid)
    user = await state(client)
    assert key["token"] not in str(user)
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=service.gateway.app),
        base_url="http://gateway",
        headers={"Authorization": "Bearer " + key["token"]},
    ) as agent:
        assert (await agent.get("/v1/models")).json()["data"][0]["id"] == "coding"
        await post(client, "keys/delete", id=user["keys"][0]["id"])
        assert (await agent.get("/v1/models")).status_code == 401
    await post(client, "routes/delete", id=rid)
    await post(client, "providers/delete", id=pid)


def test_vault_authentication_and_crash_safe_commit(tmp_path, monkeypatch):
    file = tmp_path / "vault"
    vault = Vault(file)
    vault.unlock(MASTER)
    encrypted = file.read_bytes()
    with monkeypatch.context() as m:

        def failed_replace(source, dest):
            raise OSError("disk full")

        m.setattr("os.replace", failed_replace)
        with pytest.raises(OSError):
            vault.commit({"secret": "never persisted"})
    assert file.read_bytes() == encrypted
    assert "secret" not in vault.data
    vault.lock()
    file.write_bytes(encrypted[:-1] + bytes([encrypted[-1] ^ 1]))
    with pytest.raises(VaultError):
        vault.unlock(MASTER)
    assert vault.data is None


def test_running_vault_ignores_disk_replacement_and_refuses_overwrite(tmp_path):
    path = tmp_path / "relay.vault"
    first = Vault(path)
    first.unlock(MASTER)
    old = path.read_bytes()
    first.commit({"is_original": True})
    path.write_bytes(old)
    with pytest.raises(VaultError):
        first.commit({"unexpected": True})
    other = Vault(tmp_path / "other")
    other.unlock("other-password")
    other.path.replace(path)
    with pytest.raises(VaultError):
        first.unlock("other-password")
    first.unlock(MASTER)
    assert first.data == {"is_original": True}
    with pytest.raises(VaultError):
        first.commit({"unexpected": True})
