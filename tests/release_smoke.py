"""Exercise a running packaged build with a *disposable, empty* --data-dir."""

import argparse
import asyncio
import re
import secrets
import tempfile
import tomllib
from pathlib import Path

import httpx

from scripts.demo_server import upstream
from tests.ssh_server import free_port, ssh_server
from tests.test_api import add_server, post, serve, state


async def check(port: int):
    addr = f"http://127.0.0.1:{port}"
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        upstream_port = free_port()
        key = secrets.token_urlsafe(36)
        async with (
            httpx.AsyncClient(
                base_url=addr,
                trust_env=False,
                timeout=25,
                headers={"Origin": addr, "X-Relay": "1"},
            ) as ui,
            ssh_server(root, test_password=secrets.token_urlsafe(24)) as server,
            serve(upstream(key), upstream_port),
        ):
            if (await state(ui))["initialized"]:
                raise SystemExit(
                    "This test needs a fresh --data-dir. Refusing to touch an existing vault."
                )
            index = (await ui.get("/")).raise_for_status().text
            assets = re.findall(r'(?:src|href)="(/[^"]+)"', index)
            assert len(assets) >= 3
            for asset in assets:
                response = (await ui.get(asset)).raise_for_status()
                assert response.content
                if asset.endswith(".svg"):
                    assert response.headers["content-type"].startswith("image/svg+xml")
            print("PASS bundled static assets")
            unlock = await post(ui, "unlock", password=secrets.token_urlsafe(24))
            ui.headers["X-Relay-Session"] = unlock["session"]
            sid = await add_server(ui, server)
            print("PASS encrypted vault, SSH pinning and SFTP")
            targets = []
            for path, name in [("/unavailable/v1", "outage"), ("/v1", "primary")]:
                provider = await post(
                    ui,
                    "providers/save",
                    name=name,
                    protocol="chat",
                    baseUrl=f"http://127.0.0.1:{upstream_port}{path}",
                    apiKey=key,
                )
                targets.append({"providerId": provider["id"], "model": "demo-model"})
            route = await post(ui, "routes/save", name="dev", targets=targets, strategy="priority")
            profile = await post(
                ui, "profiles/save", name="test", agent="codex", mode="gateway", routeId=route["id"]
            )
            preview = await post(ui, "preview", serverId=sid, profileId=profile["id"])
            await post(ui, "deploy", previewId=preview["previewId"])
            path = root / ".codex/config.toml"
            config = tomllib.loads(path.read_text("utf-8"))
            settings = config["model_providers"]["relay"]
            assert key not in str(config)
            assert settings["base_url"] == f"http://127.0.0.1:{server['tunnelPort']}/v1"
            async with httpx.AsyncClient(trust_env=False) as agent:
                result = await agent.post(
                    settings["base_url"] + "/responses",
                    headers={"Authorization": "Bearer " + settings["experimental_bearer_token"]},
                    json={"model": "dev", "input": "test", "stream": True},
                )
            assert result.status_code == 200 and "Relay demo OK" in result.text
            assert "response.completed" in result.text
            snapshot = await state(ui)
            assert [e["status"] for e in snapshot["stats"]["events"]] == [200, 503]
            print("PASS real reverse tunnel, 503 failover, streamed Chat -> Responses")
            await post(ui, "rollback", id=snapshot["history"][0]["id"])
            assert not path.exists() and (await state(ui))["servers"][0]["tunnel"] == "off"
            await post(ui, "lock")
            assert not (await state(ui))["unlocked"]
            print("PASS rollback, tunnel shutdown and lock")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--port", type=int, required=True)
    asyncio.run(check(parser.parse_args().port))
