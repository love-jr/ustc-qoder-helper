"""A single server process owns the account objects. Only encrypted records go to SQLite."""

import json
import os
import secrets
import sqlite3
import time
from dataclasses import asdict, dataclass, field
from pathlib import Path

from cryptography.fernet import Fernet, InvalidToken


def private_file(path: Path, value: str) -> str:
    if not path.exists():
        with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
            f.write(value + "\n")
    return path.read_text(encoding="utf-8").strip()


@dataclass(repr=False)
class Account:
    username: str
    label: str = ""
    id: str = field(default_factory=lambda: secrets.token_hex(12))
    password: str = ""
    storage: dict = field(default_factory=dict)
    threshold: float = 85
    follow_site: bool = True
    auto_checkin: bool = False
    interval: int = 15
    auto_daily: bool = False
    enabled: bool = True
    state: str = "new"
    message: str = "等待首次登录"
    snapshot: dict = field(default_factory=dict)
    checked_at: int = 0
    next_check: int = 0
    failures: int = 0
    guards: dict = field(default_factory=dict)
    events: list = field(default_factory=list)

    def log(self, message: str, kind: str = "info"):
        self.events.insert(0, {"time": int(time.time()), "kind": kind, "message": message})
        del self.events[100:]

    def public(self) -> dict:
        # Explicit allowlist. Never send credentials, browser state or raw HTML to the UI.
        data = {
            key: getattr(self, key)
            for key in (
                "id",
                "username",
                "label",
                "threshold",
                "interval",
                "auto_daily",
                "enabled",
                "state",
                "message",
                "checked_at",
                "next_check",
                "snapshot",
                "events",
                "follow_site",
                "auto_checkin",
            )
        }
        return {**data, "has_password": bool(self.password)}


class Store:
    def __init__(self, directory: Path):
        directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        self.admin = os.getenv("ADMIN_PASSWORD") or private_file(
            directory / "admin-token", secrets.token_urlsafe(22)
        )
        if len(self.admin) < 12:
            raise ValueError("管理口令至少需要 12 位，请检查 ADMIN_PASSWORD 或 admin-token")
        key = os.getenv("ENCRYPTION_KEY")
        database = directory / "accounts.sqlite3"
        if not key:
            if database.exists() and not (directory / "master.key").exists():
                raise ValueError("已有数据库，请恢复原来的 ENCRYPTION_KEY 或 master.key")
            key = private_file(directory / "master.key", Fernet.generate_key().decode())
        self.cipher = Fernet(key.encode())
        self.db = sqlite3.connect(database)
        self.db.execute("CREATE TABLE IF NOT EXISTS accounts(id TEXT PRIMARY KEY, record BLOB)")
        self.accounts = {}
        try:
            for aid, blob in self.db.execute("SELECT id, record FROM accounts ORDER BY rowid"):
                account = Account(**json.loads(self.cipher.decrypt(blob)))
                if aid != account.id:
                    raise ValueError("账号数据与索引不一致")
                if account.state == "otp":
                    account.state = "login"
                    account.message = "服务已重启，请重新登录验证"
                self.accounts[aid] = account
        except InvalidToken:
            self.db.close()
            raise ValueError("无法解密账号数据，请检查密钥") from None

    def save(self, account: Account):
        payload = self.cipher.encrypt(json.dumps(asdict(account), ensure_ascii=False).encode())
        with self.db:
            self.db.execute(
                "INSERT INTO accounts VALUES (?,?) ON CONFLICT(id) DO UPDATE SET record=excluded.record",
                (account.id, payload),
            )
        self.accounts[account.id] = account

    def delete(self, account: Account):
        with self.db:
            self.db.execute("DELETE FROM accounts WHERE id=?", (account.id,))
        self.accounts.pop(account.id)

    def close(self):
        self.db.close()
