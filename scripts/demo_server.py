"""Run an isolated demo SSH home and a fixture Chat Completions provider.

From the repo root, run python -m scripts.demo_server. Use the printed
temporary credentials in Relay. Press Ctrl+C to remove the temporary home.
"""

import asyncio
import json
import secrets
import socket
import tempfile
from pathlib import Path

import asyncssh
import uvicorn
from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import StreamingResponse

from tests.ssh_server import PosixSFTPServer, ssh_server

LOOPBACK = "127.0.0.1"


class DemoSFTP(PosixSFTPServer):
    """Prevent link creation or addressing other drives inside the test home."""

    def map_path(self, path):
        if b":" in path or b"\\" in path or b".." in path.split(b"/"):
            raise asyncssh.SFTPPermissionDenied("Only the test home is available")
        return super().map_path(path)

    def symlink(self, oldpath, newpath):
        raise asyncssh.SFTPPermissionDenied("No links allowed")

    def link(self, oldpath, newpath):
        raise asyncssh.SFTPPermissionDenied("No links allowed")


def upstream(key: str) -> FastAPI:
    app = FastAPI(openapi_url=None, docs_url=None, redoc_url=None)

    @app.post("/v1/chat/completions")
    @app.post("/unavailable/v1/chat/completions")
    async def completions(request: Request):
        if request.headers.get("authorization") != f"Bearer {key}":
            raise HTTPException(401, "Demo key required")
        if request.url.path.startswith("/unavailable/"):
            raise HTTPException(503, "Simulated outage")
        payload = await request.json()
        answer = {"role": "assistant", "content": "Relay demo OK"}
        usage = {"prompt_tokens": 8, "completion_tokens": 3, "total_tokens": 11}
        meta = {"id": "chatcmpl-demo", "model": payload.get("model", "demo-model"), "created": 1}
        if not payload.get("stream"):
            return {
                **meta,
                "object": "chat.completion",
                "choices": [{"index": 0, "message": answer, "finish_reason": "stop"}],
                "usage": usage,
            }

        async def events():
            chunk = {**meta, "object": "chat.completion.chunk"}
            for delta, reason in [(answer, None), ({}, "stop")]:
                choice = {"index": 0, "delta": delta, "finish_reason": reason}
                yield "data: " + json.dumps({**chunk, "choices": [choice]}) + "\n\n"
            yield "data: " + json.dumps({**chunk, "choices": [], "usage": usage}) + "\n\n"
            yield "data: [DONE]\n\n"

        return StreamingResponse(events(), media_type="text/event-stream")

    return app


async def main():
    with tempfile.TemporaryDirectory(prefix="relay-demo-") as name, socket.socket() as sock:
        home = Path(name)
        (home / ".codex").mkdir(mode=0o700)
        (home / ".codex/config.toml").write_text(
            '# This comment should survive a merge.\nmodel_reasoning_effort = "high"\n',
            encoding="utf-8",
        )
        sock.bind((LOOPBACK, 0))
        base = f"http://{LOOPBACK}:{sock.getsockname()[1]}"
        key = "demo-" + secrets.token_urlsafe(18)
        config = uvicorn.Config(
            upstream(key), host=LOOPBACK, access_log=False, proxy_headers=False, log_level="error"
        )
        async with ssh_server(
            home, sftp_factory=DemoSFTP, test_password=secrets.token_urlsafe(12)
        ) as server:
            print(
                "Local demo only. Use disposable data. Stop with Ctrl+C.\n"
                f"SSH host         {LOOPBACK}\n"
                f"SSH port         {server['port']}\n"
                f"SSH username     {server['username']}\n"
                f"SSH password     {server['password']}\n"
                f"SSH fingerprint  {server['fingerprint']}\n"
                f"Tunnel port      {server['tunnelPort']}\n"
                f"Temporary home   {home}\n\n"
                "Protocol         Chat Completions (chat)\n"
                f"Base URL         {base}/v1\n"
                f"Outage URL       {base}/unavailable/v1\n"
                f"API key          {key}\n"
                "Model            demo-model",
                flush=True,
            )
            await uvicorn.Server(config).serve(sockets=[sock])


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        pass
