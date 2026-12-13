"""An authenticated, versioned vault. The key never goes into the browser or on disk."""

import json
import os
import secrets
import tempfile
from pathlib import Path

from cryptography.exceptions import InvalidTag
from cryptography.hazmat.primitives.ciphers.aead import AESGCM
from cryptography.hazmat.primitives.kdf.argon2 import Argon2id

MAGIC = b"RELAY\x00\x01"


class VaultError(Exception):
    pass


def empty_state() -> dict:
    return {
        "servers": [],
        "providers": [],
        "routes": [],
        "profiles": [],
        "keys": [],
        "history": [],
        "pending": None,
    }


def _derive(password: str, salt: bytes) -> bytes:
    return Argon2id(salt=salt, length=32, iterations=3, lanes=4, memory_cost=65536).derive(
        password.encode("utf-8")
    )


class Vault:
    def __init__(self, path: Path):
        self.path = path
        self.data: dict | None = None
        self._key: bytes | None = None
        self._salt = b""
        self._header = b""

    def unlock(self, password: str) -> None:
        if self._key is not None:
            # A second tab joins the current vault. Never reload a replacement
            # file into a process with existing sessions or SSH connections.
            if not secrets.compare_digest(_derive(password, self._salt), self._key):
                raise VaultError("密码错误或保险库文件已损坏")
            return
        if not self.path.exists():
            self._salt = secrets.token_bytes(16)
            self._key = _derive(password, self._salt)
            try:
                self.commit(empty_state())
            except Exception:
                self.lock()
                raise
            return

        raw = self.path.read_bytes()
        start = len(MAGIC)
        if not raw.startswith(MAGIC) or len(raw) < start + 44:
            raise VaultError("保险库格式无效或版本不兼容")
        salt = raw[start : start + 16]
        nonce = raw[start + 16 : start + 28]
        key = _derive(password, salt)
        try:
            payload = AESGCM(key).decrypt(nonce, raw[start + 28 :], MAGIC + salt)
            data = json.loads(payload)
        except (InvalidTag, ValueError) as exc:
            raise VaultError("密码错误或保险库文件已损坏") from exc
        self._salt, self._key, self.data = salt, key, data
        self._header = MAGIC + salt + nonce

    def lock(self):
        self.data = None
        self._key = None
        self._salt = b""
        self._header = b""

    def commit(self, data: dict) -> None:
        if self._key is None:
            raise VaultError("请先解锁保险库")
        if self.data is not None:
            try:
                with self.path.open("rb") as current:
                    same = current.read(len(self._header)) == self._header
            except FileNotFoundError:
                same = False
            if not same:
                raise VaultError("保险库文件被移走或替换，已停止写入。请检查数据目录并重启。")
        nonce = secrets.token_bytes(12)
        header = MAGIC + self._salt
        plain = json.dumps(
            data, ensure_ascii=False, allow_nan=False, separators=(",", ":")
        ).encode()
        encrypted = AESGCM(self._key).encrypt(nonce, plain, header)
        self.path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        fd, tmp = tempfile.mkstemp(dir=self.path.parent, prefix=".relay-")
        try:
            with os.fdopen(fd, "wb") as f:
                f.write(header + nonce + encrypted)
                f.flush()
                os.fsync(f.fileno())
            os.replace(tmp, self.path)
        finally:
            Path(tmp).unlink(missing_ok=True)
        self.data = data
        self._header = header + nonce
