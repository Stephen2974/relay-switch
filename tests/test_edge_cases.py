"""Regression tests for deployment dependencies and recovery in a working SSH home."""

import tomllib

import httpx
import pytest
from fastapi import HTTPException

from relay import catalog
from relay.api import build_api
from relay.service import Relay
from relay.vault import empty_state
from tests.ssh_server import free_port, ssh_server


@pytest.fixture
async def workspace(tmp_path):
    home = tmp_path / "home"
    home.mkdir(mode=0o700)
    service = Relay(tmp_path / "private", free_port())
    try:
        async with ssh_server(home) as host:
            session, cookie = await service.unlock("fixture-password", None)
            host["id"] = ""
            host["id"] = (await service.save("servers", catalog.Server(**host)))["id"]
            yield service, host, home, session, cookie
    finally:
        await service.lock()
        await service.gateway.close()


async def deployed(service, host, profile):
    preview = await service.preview(host["id"], profile)
    await service.deploy(preview["previewId"])
    return service.data["history"][0]["id"]


async def test_gateway_dependencies_protected_until_both_deployments_rolled_back(workspace):
    service, host, home, *_ = workspace
    provider = catalog.Provider(
        name="Example", protocol="openai", baseUrl="https://example.test/v1", apiKey="test-key"
    )
    pid = (await service.save("providers", provider))["id"]
    route = catalog.Route(
        name="main",
        strategy="priority",
        targets=[catalog.Target(providerId=pid, model="test-model")],
    )
    rid = (await service.save("routes", route))["id"]
    primary = catalog.Profile(name="A", agent="codex", mode="gateway", routeId=rid)
    secondary = catalog.Profile(
        name="B", agent="codex", mode="direct", providerId=pid, model="test-model"
    )
    a = (await service.save("profiles", primary))["id"]
    b = (await service.save("profiles", secondary))["id"]
    first = await deployed(service, host, a)
    config = home / ".codex/config.toml"
    original = config.read_bytes()
    second = await deployed(service, host, b)
    assert service.gateway_config()["keys"] == []

    # Move the library template away from this route. The *deployed* key
    # must still protect the original route throughout the rollback chain.
    another = route.model_copy(update={"name": "other"})
    new_id = (await service.save("routes", another))["id"]
    await service.save("profiles", primary.model_copy(update={"id": a, "routeId": new_id}))
    updated = catalog.Server(**{**host, "tunnelPort": 1025 if host["tunnelPort"] != 1025 else 1026})
    for section, ref in (("routes", rid), ("profiles", a)):
        with pytest.raises(HTTPException) as exc:
            await service.delete(section, ref)
        assert exc.value.status_code == 409
    with pytest.raises(HTTPException) as exc:
        await service.save("servers", updated)
    assert exc.value.status_code == 409

    await service.rollback(second)
    assert config.read_bytes() == original
    provider = tomllib.loads(original.decode())["model_providers"]["relay"]
    assert provider["base_url"] == f"http://127.0.0.1:{host['tunnelPort']}/v1"
    assert service.gateway_config()["keys"][0]["routeId"] == rid
    assert service.tunnels.status(host["id"]) == "online"
    await service.rollback(first)
    assert not config.exists()
    assert service.gateway_config()["keys"] == []
    assert service.tunnels.status(host["id"]) == "off"
    await service.save("servers", updated)
    await service.delete("profiles", a)
    await service.delete("routes", rid)


async def test_active_rollback_survives_global_history_limit(workspace):
    service, host, home, *_ = workspace
    initial = catalog.Profile(name="A", agent="claude", mode="custom", config="{}")
    other = catalog.Profile(name="B", agent="codex", mode="custom", config='model = "x"')
    a = (await service.save("profiles", initial))["id"]
    b = (await service.save("profiles", other))["id"]
    first = await deployed(service, host, a)
    # Position this still-active configuration at the history cutoff.
    history = service.data["history"]
    archived = {k: v for k, v in history[0].items() if k not in {"before", "after", "previous"}}
    prior = [dict(archived, id=str(i), action="rollback") for i in range(49)]
    service.commit(dict(service.data, history=[*prior, *history]))
    await deployed(service, host, b)
    assert any(e["id"] == first and e["canRollback"] for e in service.state(True)["history"])
    await service.rollback(first)
    assert not (home / ".claude/settings.json").exists()
    assert (home / ".codex/config.toml").exists()


async def test_only_credentials_can_be_repaired_while_recovery_pending(workspace):
    service, host, home, session, cookie = workspace
    path = ".claude/settings.json"
    (home / ".claude").mkdir(mode=0o700)
    (home / path).write_bytes(b'{"changed":true}')
    pending = {
        "agent": "claude",
        "serverId": host["id"],
        "serverName": host["name"],
        "profileName": "Interrupted",
        "paths": [path],
        "before": {path: "{}"},
        "after": {path: '{"changed":true}'},
    }
    await service.save("servers", catalog.Server(**{**host, "password": "obsolete"}))
    service.commit(dict(service.data, pending=pending))
    app = build_api(service, 17000)
    async with httpx.AsyncClient(
        base_url="http://127.0.0.1:17000/api/",
        transport=httpx.ASGITransport(app=app),
        headers={"X-Relay": "1", "X-Relay-Session": session},
        cookies={"relay-browser-17000": cookie},
    ) as api:
        assert (await api.post("recover", json={})).status_code == 409
        for field, replacement in [("name", "other"), ("host", "other"), ("id", "")]:
            response = await api.post("servers/save", json={**host, field: replacement})
            assert response.status_code == 409
        assert (await api.post("servers/save", json=host)).status_code == 200
        assert service.data["pending"] == pending
        assert (await api.post("recover", json={})).status_code == 200
    assert service.data["pending"] is None
    assert (home / path).read_bytes() == b"{}"


def test_rebuilt_host_can_be_added_without_redirecting_existing_backups():
    data = empty_state()
    original = catalog.Server(
        host="example.test",
        username="tester",
        name="Original",
        auth="agent",
        fingerprint="SHA256:" + "A" * 43,
    )
    row = catalog.save(data, "servers", original)
    row["deployed"] = True
    new = original.model_copy(update={"fingerprint": "SHA256:" + "B" * 43, "name": "New"})
    with pytest.raises(HTTPException):
        catalog.save(data, "servers", new.model_copy(update={"id": row["id"]}))
    with pytest.raises(HTTPException):
        catalog.save(data, "servers", original.model_copy(update={"name": "Duplicate"}))
    added = catalog.save(data, "servers", new)
    assert added["id"] != row["id"]
    assert row["fingerprint"] == original.fingerprint
    assert added["fingerprint"] == new.fingerprint
