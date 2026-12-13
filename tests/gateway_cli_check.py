"""Optional client integration test with a temporary home and a local fake model.

Run from the repo root with the dev environment, passing absolute paths to
standalone executables (not shell wrappers).

    uv run python -m tests.gateway_cli_check --codex /path/to/codex --claude /path/to/claude
"""

import argparse
import asyncio
import json
import os
import secrets
import socket
import subprocess
from pathlib import Path
from tempfile import TemporaryDirectory

import httpx
import uvicorn

from relay.profiles import render
from tests.test_gateway import routed

EXPECTED = "RELAY_CLI_CHECK_OK"


def _environment(home: Path) -> dict[str, str]:
    # Do not inherit auth, CLI state, MCP, proxy or telemetry variables.
    env = {
        k: os.environ[k]
        for k in ("SystemRoot", "WINDIR", "COMSPEC", "PATHEXT", "PATH")
        if k in os.environ
    }
    env.update(
        {
            key: str(home)
            for key in ("HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "TMPDIR")
        }
    )
    return {
        **env,
        "CODEX_HOME": str(home / ".codex"),
        "CLAUDE_CONFIG_DIR": str(home / ".claude"),
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
        "DISABLE_AUTOUPDATER": "1",
        "HTTP_PROXY": "http://127.0.0.1:1",
        "HTTPS_PROXY": "http://127.0.0.1:1",
        "NO_PROXY": "127.0.0.1,localhost",
        "GIT_CONFIG_NOSYSTEM": "1",
    }


def _run(agent: str, binary: Path, url: str, token: str):
    with TemporaryDirectory(prefix="relay-smoke-") as tmp:
        home = Path(tmp)
        work = home / "empty"
        work.mkdir()
        profile = {"agent": agent, "mode": "gateway", "config": "", "authConfig": ""}
        prompt = "Reply with OK. Do not call any tools."
        if agent == "codex":
            profile["config"] = (
                'analytics.enabled = false\notel.metrics_exporter = "none"\ncheck_for_update_on_startup = false\n'
            )
            path = ".codex/config.toml"
            args = [
                "exec",
                "--skip-git-repo-check",
                "--sandbox",
                "read-only",
                "--ephemeral",
                prompt,
            ]
        else:
            path = ".claude/settings.json"
            args = [
                "--restricted",
                "--settings",
                str(home / path),
                "--tools",
                "",
                "--no-session-persistence",
                "-p",
                prompt,
            ]
        config = render(profile, {path: None}, url, "primary", token)[path]
        (home / path).parent.mkdir()
        (home / path).write_text(config, encoding="utf-8")
        proc = subprocess.run(
            [str(binary), *args],
            cwd=work,
            env=_environment(home),
            stdin=subprocess.DEVNULL,
            capture_output=True,
            timeout=45,
            check=False,
        )
        if proc.returncode or EXPECTED.encode() not in proc.stdout:
            summary = (
                (proc.stdout + proc.stderr).decode(errors="replace").replace(token, "<hidden>")
            )
            raise RuntimeError(f"{agent} failed ({proc.returncode})\n{summary[-1500:]}")


async def check(agent: str, binary: Path):
    def upstream(req):
        assert req.url.path == "/v1/chat/completions"
        payload = json.loads(req.content)
        assert payload["model"] == "actual-0"
        assert req.headers["authorization"] == "Bearer private-0"
        if not payload.get("stream"):
            return httpx.Response(
                200, json={"choices": [{"message": {"content": EXPECTED}, "finish_reason": "stop"}]}
            )
        events = [
            {"choices": [{"index": 0, "delta": {"role": "assistant", "content": EXPECTED}}]},
            {"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]},
            {"choices": [], "usage": {"prompt_tokens": 7, "completion_tokens": 5}},
        ]
        body = "".join("data: " + json.dumps(e) + "\n\n" for e in events) + "data: [DONE]\n\n"
        return httpx.Response(200, headers={"Content-Type": "text/event-stream"}, content=body)

    async with routed(upstream, "chat") as (_, gateway, config):
        token = secrets.token_urlsafe(32)
        config["keys"] = [{"token": token, "routeId": "1"}]
        server = uvicorn.Server(uvicorn.Config(gateway.app, log_level="error", access_log=False))
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            url = f"http://127.0.0.1:{sock.getsockname()[1]}"
            task = asyncio.create_task(server.serve(sockets=[sock]))
            try:
                while not server.started:
                    if task.done():
                        await task
                        raise RuntimeError("Local gateway did not start")
                    await asyncio.sleep(0.01)
                await asyncio.to_thread(_run, agent, binary, url, token)
                assert gateway.stats()["requests"] and not gateway.stats()["failures"]
                print(f"PASS {agent} -> Gateway -> simulated Chat Completions upstream")
            finally:
                server.should_exit = True
                await task


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    for name in ("codex", "claude"):
        parser.add_argument("--" + name, type=Path)
    entries = {k: v for k, v in vars(parser.parse_args()).items() if v}
    if not entries:
        parser.error("Supply --codex or --claude")
    for name, executable in entries.items():
        if not executable.is_absolute() or executable.suffix.lower() in (".cmd", ".bat", ".ps1"):
            parser.error("Pass the absolute path to the native executable")
        asyncio.run(check(name, executable.resolve(strict=True)))
