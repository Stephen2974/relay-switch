"""Pinned SSH connections, SFTP-only configuration writes and reverse tunnels."""

import asyncio
import hmac
import secrets
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager, suppress
from ipaddress import ip_address
from pathlib import Path, PurePosixPath
from weakref import WeakValueDictionary

import asyncssh


class RemoteError(Exception):
    """An error safe to display to the operator."""


class _AuthError(RemoteError):
    """Do not keep retrying a changed host key or a rejected credential."""


_PATHS = frozenset(
    {
        ".codex/config.toml",
        ".codex/auth.json",
        ".claude/settings.json",
        ".config/opencode/opencode.json",
        ".gemini/.env",
        ".gemini/settings.json",
    }
)
_MAX_SIZE = 256 * 1024
_CONNECT_TIMEOUT = 15
_IO_TIMEOUT = 60
_locks: WeakValueDictionary[tuple, asyncio.Lock] = WeakValueDictionary()


def _validate(paths) -> None:
    if not paths or not _PATHS.issuperset(paths):
        raise RemoteError("只允许操作受支持的 Agent 配置文件。")


class _PinnedClient(asyncssh.SSHClient):
    def __init__(self, fingerprint: str):
        self._expected = fingerprint

    def validate_host_public_key(self, host, addr, port, key):
        return hmac.compare_digest(self._expected, key.get_fingerprint("sha256"))


async def probe(server: dict) -> str:
    """Retrieve the candidate host key without attempting user authentication."""
    try:
        async with asyncio.timeout(_CONNECT_TIMEOUT):
            key = await asyncssh.get_server_host_key(
                server["host"],
                server["port"],
                config=None,
                options=asyncssh.SSHClientConnectionOptions(
                    config=None, client_keys=None, agent_path=None
                ),
            )
    except TimeoutError:
        raise RemoteError("读取主机指纹超时，请检查服务器地址和 SSH 端口。") from None
    except (OSError, ValueError, asyncssh.Error):
        raise RemoteError("无法读取主机指纹，请检查服务器地址和 SSH 端口。") from None
    if key is None:
        raise RemoteError("服务器没有提供可验证的 SSH 主机密钥。")
    return key.get_fingerprint("sha256")


def _load_key(path: str, passphrase: str | None):
    if path.startswith(("\\\\", "//")):
        raise _AuthError("请使用本机上的 SSH 私钥文件。")
    key = Path(path).expanduser()
    if not key.is_file():
        raise _AuthError("找不到本机 SSH 私钥文件，请检查路径。")
    with key.open("rb") as src:
        data = src.read(_MAX_SIZE + 1)
    if len(data) > _MAX_SIZE:
        raise _AuthError("SSH 私钥文件过大。")
    return asyncssh.import_private_key(data, passphrase)


@asynccontextmanager
async def _credentials(server: dict) -> AsyncIterator[dict]:
    auth = server["auth"]
    if auth == "password":
        if not server.get("password"):
            raise _AuthError("请填写 SSH 登录密码。")
        yield {"password": server["password"], "client_keys": None}
    elif auth == "key":
        if not server.get("keyPath"):
            raise _AuthError("请填写本机 SSH 私钥路径。")
        try:
            key = await asyncio.to_thread(
                _load_key,
                server["keyPath"],
                server.get("passphrase") or None,
            )
        except (OSError, ValueError, RuntimeError, asyncssh.Error):
            raise _AuthError("无法读取 SSH 私钥，请检查本机路径、格式和私钥口令。") from None
        yield {"client_keys": [key]}
    elif auth == "agent":
        # Explicit keys avoid silently trying other identities in ~/.ssh.
        try:
            agent = await asyncssh.connect_agent()
        except (OSError, ValueError, asyncssh.Error):
            raise _AuthError("无法连接本机 SSH Agent，请确认代理服务已启动。") from None
        async with agent:
            keys = await agent.get_keys()
            if not keys:
                raise _AuthError("本机 SSH Agent 中没有可用的密钥。")
            yield {"client_keys": keys}
    else:
        raise _AuthError("不支持该 SSH 认证方式。")


@asynccontextmanager
async def _connection(server: dict) -> AsyncIterator[asyncssh.SSHClientConnection]:
    pin = server.get("fingerprint")
    if not pin or not pin.isascii():
        raise _AuthError("请先核对并确认 SSH 主机指纹。")
    try:
        async with asyncio.timeout(_CONNECT_TIMEOUT), _credentials(server) as options:
            conn = await asyncssh.connect(
                server["host"],
                port=server["port"],
                username=server["username"],
                # None would disable validation; an empty triple forces the pin
                # callback even if a different key is in the OS known_hosts.
                known_hosts=((), (), ()),
                client_factory=lambda: _PinnedClient(pin),
                config=None,
                agent_path=None,
                gss_kex=False,
                gss_auth=False,
                x509_trusted_certs=None,
                x509_trusted_cert_paths=None,
                keepalive_interval=15,
                keepalive_count_max=3,
                **options,
            )
        async with conn:
            yield conn
    except asyncssh.HostKeyNotVerifiable:
        raise _AuthError("SSH 主机指纹与记录不符，已终止连接。请通过可信渠道重新核对。") from None
    except asyncssh.PermissionDenied:
        raise _AuthError("SSH 认证失败，请核对用户名、密码或密钥。") from None
    except asyncssh.ChannelListenError:
        raise RemoteError("无法开启反向隧道，请检查远端端口是否占用及 SSH 转发权限。") from None
    except asyncssh.ChannelOpenError:
        raise RemoteError("无法打开 SFTP，请检查服务器是否启用了 SFTP 子系统。") from None
    except asyncssh.SFTPPermissionDenied:
        raise RemoteError("远端文件权限不足，请检查 SSH 用户对配置目录的读写权限。") from None
    except asyncssh.SFTPOpUnsupported:
        raise RemoteError("远端 SFTP 缺少必要的操作支持，请使用启用原子重命名的服务。") from None
    except asyncssh.SFTPError:
        raise RemoteError("远端文件操作失败，请检查 SFTP、可用空间及文件权限。") from None
    except TimeoutError:
        raise RemoteError("SSH 操作超时，请检查网络和远端配置状态。") from None
    except (OSError, ValueError, asyncssh.Error):
        raise RemoteError("SSH 连接失败或中断，请检查网络、地址和端口。") from None


async def check(server: dict) -> None:
    async with (
        _connection(server) as conn,
        asyncio.timeout(_CONNECT_TIMEOUT),
        conn.start_sftp_client() as sftp,
    ):
        await sftp.realpath(".")


async def _directory(sftp, path: str, *, create=False) -> bool:
    """Walk the home-relative path without traversing existing symlinks."""
    for directory in reversed(PurePosixPath(path).parents):
        try:
            attrs = await sftp.lstat(directory)
        except asyncssh.SFTPNoSuchFile:
            if not create:
                return False
            await sftp.mkdir(directory, asyncssh.SFTPAttrs(permissions=0o700))
            attrs = await sftp.lstat(directory)
        if attrs.type != asyncssh.FILEXFER_TYPE_DIRECTORY:
            raise RemoteError(f"拒绝访问符号链接或非常规目录 ~/{directory}。")
        if attrs.permissions is not None and attrs.permissions & 0o002:
            raise RemoteError(f"~/{directory} 允许其他用户写入，请先收紧目录权限。")
    return True


async def _read(sftp, path: str) -> str | None:
    if not await _directory(sftp, path):
        return None
    try:
        attrs = await sftp.lstat(path)
    except asyncssh.SFTPNoSuchFile:
        return None
    if attrs.type != asyncssh.FILEXFER_TYPE_REGULAR:
        raise RemoteError(f"拒绝读取符号链接或非常规文件 ~/{path}。")
    if attrs.size is not None and attrs.size > _MAX_SIZE:
        raise RemoteError(f"~/{path} 超过 256 KiB，已停止读取。")
    async with sftp.open(path, "rb") as stream:
        data = await stream.read(_MAX_SIZE + 1)
    if len(data) > _MAX_SIZE:
        raise RemoteError(f"~/{path} 超过 256 KiB，已停止读取。")
    try:
        return data.decode("utf-8")
    except UnicodeDecodeError:
        raise RemoteError(f"~/{path} 不是 UTF-8 文本，已停止操作。") from None


async def read_files(server: dict, paths: list[str]) -> dict[str, str | None]:
    _validate(paths)
    async with (
        _connection(server) as conn,
        asyncio.timeout(_IO_TIMEOUT),
        conn.start_sftp_client() as sftp,
    ):
        return {path: await _read(sftp, path) for path in paths}


async def _stage(sftp, path: str, content: str, temps: set[str]) -> str:
    """Create a private sibling so replacement never exposes partial content."""
    await _directory(sftp, path, create=True)
    tmp = f"{path}.relay-{secrets.token_hex(12)}.tmp"
    attrs = asyncssh.SFTPAttrs(permissions=0o600)
    async with sftp.open(tmp, "xb", attrs=attrs) as stream:
        temps.add(tmp)
        mode = (await stream.stat()).permissions
        if mode is None or mode & 0o777 != 0o600:
            raise RemoteError("远端 SFTP 未按要求创建仅所有者可读写的文件，已停止操作。")
        await stream.write(content.encode("utf-8"))
        with suppress(asyncssh.SFTPOpUnsupported):
            await stream.fsync()
    return tmp


async def _commit(sftp, path, expected, tmp, temps):
    if await _read(sftp, path) != expected:
        raise RemoteError(f"~/{path} 在预览后已被修改，请重新预览。")
    if tmp is None:
        await sftp.remove(path)
    else:
        if expected is None:
            await sftp.rename(tmp, path)
        else:
            await sftp.posix_rename(tmp, path)
        temps.remove(tmp)


async def _apply(sftp, before: dict, after: dict) -> None:
    staged = {}
    temps: set[str] = set()
    committed = []
    try:
        async with asyncio.timeout(_IO_TIMEOUT):
            for path, expected in before.items():
                if await _read(sftp, path) != expected:
                    raise RemoteError(f"~/{path} 在预览后已被修改，请重新预览。")
            for path, value in after.items():
                if value != before[path]:
                    staged[path] = None if value is None else await _stage(sftp, path, value, temps)
            for path, tmp in staged.items():
                await _commit(sftp, path, before[path], tmp, temps)
                committed.append(path)
            for path in committed:
                if await _read(sftp, path) != after[path]:
                    raise RemoteError("远端配置写入后校验失败。")
    except (Exception, asyncio.CancelledError):
        # SFTP provides per-file atomic renames only. Undo the applied prefix
        # without clobbering intervening changes by another writer.
        pending = []
        for path in reversed(committed):
            try:
                async with asyncio.timeout(_CONNECT_TIMEOUT):
                    old = before[path]
                    undo = None if old is None else await _stage(sftp, path, old, temps)
                    await _commit(sftp, path, after[path], undo, temps)
            except (RemoteError, OSError, ValueError, asyncssh.Error):
                pending.append(path)
        if pending:
            raise RemoteError("自动回滚未完成，请核对并从备份恢复 " + "、".join(pending)) from None
        raise
    finally:
        for tmp in temps:
            with suppress(OSError, asyncssh.Error):
                async with asyncio.timeout(5):
                    await sftp.remove(tmp)


async def write_files(
    server: dict, before: dict[str, str | None], after: dict[str, str | None]
) -> None:
    """Check the preview, stage all writes and atomically replace each file."""
    _validate(before)
    if before.keys() != after.keys():
        raise RemoteError("部署清单与预览不一致，请重新预览。")
    for value in after.values():
        if value is not None and len(value.encode("utf-8")) > _MAX_SIZE:
            raise RemoteError("配置文件不能超过 256 KiB。")
    target = (server["host"], server["port"], server["username"])
    lock = _locks.setdefault(target, asyncio.Lock())
    async with (
        lock,
        _connection(server) as conn,
        asyncio.timeout(_IO_TIMEOUT + 30),
        conn.start_sftp_client() as sftp,
    ):
        await _apply(sftp, before, after)


class TunnelManager:
    """Maintain one reverse loopback forward per server until explicitly stopped."""

    def __init__(self, local_port: int):
        self._local_port = local_port
        self._status: dict[str, str] = {}
        self._servers: dict[str, dict] = {}
        self._tasks: dict[str, asyncio.Task] = {}
        self._locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()

    def status(self, server_id: str) -> str:
        return self._status.get(server_id, "off")

    async def start(self, server: dict) -> None:
        sid = server["id"]
        async with self._locks.setdefault(sid, asyncio.Lock()):
            if self._servers.get(sid) == server and self.status(sid) == "online":
                return
            await self._stop(sid)
            self._status[sid] = "connecting"
            self._servers[sid] = server.copy()
            ready = asyncio.get_running_loop().create_future()
            self._tasks[sid] = asyncio.create_task(self._run(self._servers[sid], ready))
            try:
                error = await ready
            except asyncio.CancelledError:
                await self._stop(sid)
                raise
            if error:
                raise RemoteError(error)

    async def _run(self, server: dict, ready: asyncio.Future) -> None:
        sid = server["id"]
        delay = 1
        try:
            while True:
                try:
                    async with _connection(server) as conn:

                        def forward(host, port):
                            # Some servers override the requested bind address.
                            # Accept only loopback sources even in that case.
                            try:
                                local = ip_address(host).is_loopback
                            except ValueError:
                                local = False
                            if not local:
                                raise asyncssh.ChannelOpenError(
                                    asyncssh.OPEN_ADMINISTRATIVELY_PROHIBITED, "Loopback only"
                                )
                            return conn.forward_connection("127.0.0.1", self._local_port)

                        async with asyncio.timeout(_CONNECT_TIMEOUT):
                            await conn.create_server(forward, "127.0.0.1", server["tunnelPort"])
                        self._status[sid] = "online"
                        delay = 1
                        if not ready.done():
                            ready.set_result(None)
                        await conn.wait_closed()
                except RemoteError as exc:
                    if isinstance(exc, _AuthError) or not ready.done():
                        self._status[sid] = "error"
                        if not ready.done():
                            ready.set_result(str(exc))
                        return
                self._status[sid] = "retrying"
                await asyncio.sleep(delay)
                delay = min(30, delay * 2)
        finally:
            self._servers.pop(sid, None)
            self._tasks.pop(sid, None)
            if not ready.done():
                ready.set_result("SSH 隧道未能启动。")

    async def _stop(self, sid: str) -> None:
        task = self._tasks.pop(sid, None)
        if task:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
        self._servers.pop(sid, None)
        self._status.pop(sid, None)

    async def stop(self, server_id: str) -> None:
        async with self._locks.setdefault(server_id, asyncio.Lock()):
            await self._stop(server_id)

    async def close(self) -> None:
        await asyncio.gather(*(self.stop(sid) for sid in tuple(self._status)))
