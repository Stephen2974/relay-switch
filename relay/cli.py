"""Start both loopback listeners as one process, or fail before opening the UI."""

import argparse
import asyncio
import contextlib
import signal
import socket
import sys
import warnings
import webbrowser
from pathlib import Path

import uvicorn
from filelock import FileLock, Timeout

from . import __version__


class Server(uvicorn.Server):
    def capture_signals(self):
        # A single signal handler below stops both listeners together.
        return contextlib.nullcontext()


def assets() -> Path:
    package = Path(__file__).resolve().parent
    installed = package / "static"
    if installed.is_dir():
        return installed
    return package.parent / "web" / "dist"


def bind(port):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    try:
        if sys.platform == "win32":
            s.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
        else:
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        s.bind(("127.0.0.1", port))
        s.listen(128)
        s.setblocking(False)
        return s
    except OSError:
        s.close()
        raise


def listener(app):
    return Server(
        uvicorn.Config(
            app,
            access_log=False,
            log_level="warning",
            proxy_headers=False,
            server_header=False,
            loop="asyncio",
            http="h11",
            ws="none",
            lifespan="off",
            timeout_graceful_shutdown=15,
        )
    )


async def run(args, ui_socket, gateway_socket):
    with warnings.catch_warnings():
        warnings.filterwarnings("ignore", message="DSA is deprecated.*", module="asyncssh.*")
        from .api import build_api
        from .service import Relay

    static = None if args.api_only else assets()
    if static is not None and not (static / "index.html").is_file():
        raise SystemExit(
            "缺少界面资源。请先执行 npm --prefix web ci 和 npm --prefix web run build。"
        )
    service = Relay(args.data_dir, args.gateway_port)
    admin = listener(build_api(service, args.port, static))
    gateway = listener(service.gateway.app)

    def shutdown(*_):
        admin.should_exit = gateway.should_exit = True

    signals = {s: signal.signal(s, shutdown) for s in (signal.SIGINT, signal.SIGTERM)}
    processes = [
        asyncio.create_task(admin.serve(sockets=[ui_socket])),
        asyncio.create_task(gateway.serve(sockets=[gateway_socket])),
    ]
    try:
        while not (admin.started and gateway.started):
            if any(t.done() for t in processes):
                raise RuntimeError("服务启动失败。")
            await asyncio.sleep(0.04)
        url = f"http://127.0.0.1:{args.port}"
        print(
            f"\n  Relay {__version__}   {url}\n  Gateway      http://127.0.0.1:{args.gateway_port}"
        )
        print("\n  请保留此窗口以维持 SSH 隧道和网关。按 Ctrl+C 停止服务。\n", flush=True)
        if not args.no_browser and not args.api_only:
            await asyncio.to_thread(webbrowser.open, url)
        await asyncio.wait(processes, return_when=asyncio.FIRST_COMPLETED)
    finally:
        shutdown()
        await asyncio.gather(*processes, return_exceptions=True)
        await service.lock()
        await service.gateway.close()
        for s, handler in signals.items():
            signal.signal(s, handler)


def main():
    parser = argparse.ArgumentParser(prog="relay-switch", description="Relay 本地 SSH 配置中心")
    parser.add_argument("--version", action="version", version=__version__)
    parser.add_argument("--port", type=int, default=17430, help="本机管理端口")
    parser.add_argument("--gateway-port", type=int, default=17431, help="本机网关端口")
    parser.add_argument("--data-dir", type=Path, default=Path.home() / ".relay-switch")
    parser.add_argument("--no-browser", action="store_true", help="不自动打开浏览器")
    parser.add_argument("--api-only", action="store_true", help="仅用于开发，关闭静态资源服务")
    args = parser.parse_args()
    if args.port == args.gateway_port or not all(
        1 <= p <= 65535 for p in (args.port, args.gateway_port)
    ):
        parser.error("请填写两个不同的有效端口。")
    try:
        args.data_dir = args.data_dir.expanduser().resolve()
        args.data_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        with (
            FileLock(args.data_dir / "relay.lock", timeout=0),
            bind(args.port) as ui_socket,
            bind(args.gateway_port) as gateway_socket,
        ):
            asyncio.run(run(args, ui_socket, gateway_socket))
    except KeyboardInterrupt:
        return
    except Timeout:
        raise SystemExit("此数据目录已由另一个 Relay 进程使用。") from None
    except OSError as exc:
        raise SystemExit(f"无法启动，请检查端口是否被占用及数据目录权限。{exc}") from None
