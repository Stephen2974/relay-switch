import asyncio
import stat

import asyncssh
import pytest

from relay import remote
from tests.ssh_server import PosixSFTPServer, ssh_server

CONFIG = ".codex/config.toml"
AUTH = ".codex/auth.json"


async def test_probe_and_pin_run_before_authentication(tmp_path):
    attempted = []
    async with ssh_server(tmp_path, passwords=attempted) as server:
        assert await remote.probe(server) == server["fingerprint"]
        for fingerprint in ("", asyncssh.generate_private_key("ssh-ed25519").get_fingerprint()):
            with pytest.raises(remote.RemoteError, match="指纹"):
                await remote.check({**server, "fingerprint": fingerprint})
        assert attempted == []
        with pytest.raises(remote.RemoteError, match="认证") as error:
            await remote.check({**server, "password": "incorrect-password"})
        assert "incorrect-password" not in str(error.value)
        await remote.check(server)
        assert attempted[-1] == server["password"]


async def test_key_and_agent_auth_do_not_fall_back_to_password(tmp_path, monkeypatch):
    key = asyncssh.generate_private_key("ssh-ed25519")
    path = tmp_path / "example-key"
    key.write_private_key(path, passphrase="protected", rounds=50)
    attempted = []

    class MockAgent:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *args):
            pass

        async def get_keys(self):
            return [key]

    async def agent():
        return MockAgent()

    monkeypatch.setattr(asyncssh, "connect_agent", agent)
    async with ssh_server(tmp_path, passwords=attempted, client_key=key.convert_to_public()) as s:
        await remote.check({**s, "auth": "agent"})
        s.update(auth="key", keyPath=str(path), passphrase="protected")
        await remote.check(s)
        with pytest.raises(remote.RemoteError, match="私钥"):
            await remote.check({**s, "passphrase": "not-my-passphrase"})
        with pytest.raises(remote.RemoteError, match="私钥"):
            await remote.check({**s, "keyPath": str(tmp_path)})
        assert attempted == []


async def test_sftp_atomic_write_permissions_update_and_restore(tmp_path):
    requested_modes = []

    class Permissions(PosixSFTPServer):
        def mkdir(self, path, attrs):
            requested_modes.append(("dir", attrs.permissions))
            return super().mkdir(path, attrs)

        def open(self, path, pflags, attrs):
            if pflags & asyncssh.FXF_WRITE:
                assert pflags & asyncssh.FXF_EXCL
                requested_modes.append(("file", attrs.permissions))
            return super().open(path, pflags, attrs)

    async with ssh_server(tmp_path, sftp_factory=Permissions) as server:
        paths = [AUTH, CONFIG, ".config/opencode/opencode.json"]
        before = dict.fromkeys(paths)
        assert await remote.read_files(server, paths) == before
        assert not list(tmp_path.iterdir())
        after = {AUTH: "{}", CONFIG: 'model = "模型"\r\n', paths[2]: ""}
        await remote.write_files(server, before, after)
        assert await remote.read_files(server, paths) == after
        assert requested_modes.count(("dir", 0o700)) == 3
        assert requested_modes.count(("file", 0o600)) == 3
        updated = {**after, CONFIG: "# changed\n"}
        await remote.write_files(server, after, updated)
        assert await remote.read_files(server, paths) == updated
        assert requested_modes.count(("file", 0o600)) == 4
        await remote.write_files(server, updated, before)
        assert await remote.read_files(server, paths) == before
        assert not list(tmp_path.rglob("*.tmp"))


@pytest.mark.parametrize("target", [b".codex", b".codex/config.toml"])
async def test_symlinks_are_never_followed(tmp_path, target):
    class Link(PosixSFTPServer):
        def lstat(self, path):
            if path == target:
                return asyncssh.SFTPAttrs(
                    type=asyncssh.FILEXFER_TYPE_SYMLINK, permissions=stat.S_IFLNK | 0o777
                )
            return super().lstat(path)

    (tmp_path / ".codex").mkdir()
    async with ssh_server(tmp_path, sftp_factory=Link) as s:
        with pytest.raises(remote.RemoteError, match="符号链接"):
            await remote.read_files(s, [CONFIG])
        with pytest.raises(remote.RemoteError, match="符号链接"):
            await remote.write_files(s, {CONFIG: None}, {CONFIG: "secret"})
        assert not list((tmp_path / ".codex").iterdir())


async def test_path_and_file_validation(tmp_path):
    for path in ("/.codex/auth.json", ".codex/../other", ".ssh/config", ".codex\\auth.json"):
        with pytest.raises(remote.RemoteError, match="Agent"):
            await remote.read_files({}, [path])
        with pytest.raises(remote.RemoteError, match="清单"):
            await remote.write_files({}, {CONFIG: None}, {path: "x"})
    too_long = "长" * 100_000
    with pytest.raises(remote.RemoteError, match="256"):
        await remote.write_files({}, {CONFIG: None}, {CONFIG: too_long})
    (tmp_path / ".codex").mkdir()
    async with ssh_server(tmp_path) as s:
        for content, reason in [(b"\xff", "UTF-8"), (too_long.encode(), "256")]:
            (tmp_path / CONFIG).write_bytes(content)
            with pytest.raises(remote.RemoteError, match=reason):
                await remote.read_files(s, [CONFIG])


async def test_reject_unprotected_temporary_files_before_writing(tmp_path):
    class Public(PosixSFTPServer):
        def fstat(self, file_obj):
            attrs = super().fstat(file_obj)
            attrs.permissions |= 0o004
            return attrs

        def write(self, file_obj, offset, data):
            pytest.fail("wrote sensitive data before checking remote mode")

    async with ssh_server(tmp_path, sftp_factory=Public) as s:
        with pytest.raises(remote.RemoteError, match="所有者"):
            await remote.write_files(s, {AUTH: None}, {AUTH: "private"})
        assert not list((tmp_path / ".codex").iterdir())


async def test_stale_and_concurrent_preview(tmp_path):
    async with ssh_server(tmp_path) as server:
        before = {CONFIG: None, AUTH: None}
        after = {CONFIG: "config", AUTH: "initial"}
        results = await asyncio.gather(
            remote.write_files(server, before, after),
            remote.write_files(server, before, after),
            return_exceptions=True,
        )
        assert results.count(None) == 1
        assert any(isinstance(r, remote.RemoteError) and "预览" in str(r) for r in results)
        (tmp_path / AUTH).write_bytes(b"changed")
        with pytest.raises(remote.RemoteError, match="预览"):
            await remote.write_files(server, after, before)
        assert await remote.read_files(server, list(after)) == {**after, AUTH: "changed"}


@pytest.mark.parametrize("initial", [None, "previous"])
async def test_rollback_after_second_rename_fails(tmp_path, initial):
    class FailSecond(PosixSFTPServer):
        def posix_rename(self, oldpath, newpath):
            if newpath == AUTH.encode():
                raise asyncssh.SFTPPermissionDenied("simulated permission failure")
            return super().posix_rename(oldpath, newpath)

    (tmp_path / ".codex").mkdir()
    (tmp_path / AUTH).write_bytes(b"old")
    if initial:
        (tmp_path / CONFIG).write_bytes(initial.encode())
    async with ssh_server(tmp_path, sftp_factory=FailSecond) as server:
        before = {CONFIG: initial, AUTH: "old"}
        with pytest.raises(remote.RemoteError, match="权限"):
            await remote.write_files(server, before, {CONFIG: "new", AUTH: "secret"})
        assert await remote.read_files(server, list(before)) == before
        assert not list(tmp_path.rglob("*.tmp"))


async def test_forwarded_tunnel_reconnects_and_stops(tmp_path):
    connections = []

    async def echo(reader, writer):
        writer.write(await reader.readline())
        await writer.drain()
        writer.close()
        await writer.wait_closed()

    async def round_trip(port):
        reader, writer = await asyncio.open_connection("127.0.0.1", port)
        try:
            writer.write(b"gateway\n")
            await writer.drain()
            assert await asyncio.wait_for(reader.readline(), timeout=3) == b"gateway\n"
        finally:
            writer.close()
            await writer.wait_closed()

    async with (
        await asyncio.start_server(echo, "127.0.0.1", 0) as gateway,
        ssh_server(tmp_path, connections=connections) as server,
    ):
        manager = remote.TunnelManager(gateway.sockets[0].getsockname()[1])
        sid = server["id"]
        try:
            assert manager.status(sid) == "off"
            await manager.start(server)
            await manager.start(server.copy())
            assert len(connections) == 1
            assert manager.status(sid) == "online"
            await round_trip(server["tunnelPort"])
            connections[-1].abort()
            async with asyncio.timeout(6):
                while manager.status(sid) != "retrying":
                    await asyncio.sleep(0.01)
                while manager.status(sid) != "online":
                    await asyncio.sleep(0.01)
            await round_trip(server["tunnelPort"])
            assert len(connections) == 2
            await manager.stop(sid)
            assert manager.status(sid) == "off"
        finally:
            await manager.close()


async def test_tunnel_startup_errors_are_returned(tmp_path):
    async with ssh_server(tmp_path, allow_forward=False) as s:
        manager = remote.TunnelManager(17000)
        with pytest.raises(remote.RemoteError, match="隧道"):
            await manager.start(s)
        assert manager.status(s["id"]) == "error"
        with pytest.raises(remote.RemoteError, match="指纹"):
            await manager.start({**s, "fingerprint": "wrong"})
        assert manager.status(s["id"]) == "error"
        await manager.close()
        assert manager.status(s["id"]) == "off"
