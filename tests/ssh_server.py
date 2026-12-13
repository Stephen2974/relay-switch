"""Disposable SSH/SFTP server, with a real handshake and loopback forwarding."""

import asyncio
import os
import socket
from contextlib import asynccontextmanager
from pathlib import Path

import asyncssh


class PosixSFTPServer(asyncssh.SFTPServer):
    """Windows lacks POSIX mode bits. Model them at the SFTP boundary."""

    def lstat(self, path):
        attrs = asyncssh.SFTPAttrs.from_local(super().lstat(path))
        if os.name == "nt":
            attrs.permissions &= ~0o077
        return attrs

    def fstat(self, file_obj):
        attrs = asyncssh.SFTPAttrs.from_local(super().fstat(file_obj))
        if os.name == "nt":
            attrs.permissions &= ~0o077
        return attrs


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


@asynccontextmanager
async def ssh_server(
    home: Path,
    *,
    sftp_factory=PosixSFTPServer,
    allow_forward=True,
    test_password="test-password",
    client_key=None,
    passwords=None,
    connections=None,
):
    """Yield a ready-to-use server dict mapping the given directory to ~/."""
    key = asyncssh.generate_private_key("ssh-ed25519")
    peers = connections if connections is not None else []

    class Server(asyncssh.SSHServer):
        def connection_made(self, conn):
            peers.append(conn)

        def password_auth_supported(self):
            return True

        def validate_password(self, username, password):
            if passwords is not None:
                passwords.append(password)
            return username == "tester" and password == test_password

        def public_key_auth_supported(self):
            return client_key is not None

        def validate_public_key(self, username, key):
            return username == "tester" and key == client_key

        def server_requested(self, listen_host, listen_port):
            return allow_forward and listen_host == "127.0.0.1" and listen_port > 0

    async with asyncssh.listen(
        "127.0.0.1",
        0,
        server_factory=Server,
        server_host_keys=[key],
        sftp_factory=lambda channel: sftp_factory(channel, chroot=str(home)),
    ) as service:
        try:
            yield {
                "id": "integration-server",
                "name": "Integration test",
                "host": "127.0.0.1",
                "port": service.get_port(),
                "username": "tester",
                "auth": "password",
                "password": test_password,
                "keyPath": "",
                "passphrase": "",
                "fingerprint": key.get_fingerprint("sha256"),
                "tunnelPort": free_port(),
            }
        finally:
            for conn in peers:
                conn.close()
            await asyncio.gather(*(conn.wait_closed() for conn in peers))
