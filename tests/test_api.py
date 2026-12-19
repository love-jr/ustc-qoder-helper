import httpx
import pytest
from cryptography.fernet import Fernet
from test_service import FakePortal

from helper.main import create_app
from helper.store import Account, Store


async def test_direct_access_and_encrypted_records(snapshot, tmp_path, monkeypatch):
    app = create_app(tmp_path, FakePortal(snapshot), schedule=False)
    async with (
        app.router.lifespan_context(app),
        httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as c,
    ):
        assert (await c.get("/healthz")).is_success
        assert (await c.get("/api/accounts")).json() == []
        assert not c.cookies
        assert not (tmp_path / "admin-token").exists()
        assert not (tmp_path / "tls").exists()
        assert (await c.post("/api/accounts", json={})).status_code == 403
        c.headers["X-Qoder-UI"] = "1"
        assert (await c.post("/api/login", json={})).status_code == 404
        assert (await c.post("/api/logout", json={})).status_code == 404
        assert (
            await c.post("/api/accounts", headers={"origin": "https://untrusted.invalid"}, json={})
        ).status_code == 403
        credentials = {
            "username": "sample01",
            "password": "never-print-or-store-this-unencrypted",
        }
        invalid = await c.post("/api/accounts", json={**credentials, "threshold": 101})
        assert invalid.status_code == 422 and credentials["password"] not in invalid.text
        r = await c.post("/api/accounts", json=credentials)
        assert r.is_success and r.json()["username"] == "SAMPLE01"
        assert "sensitive-cookie" not in r.text and credentials["password"] not in r.text
        saved = (await c.get("/api/accounts")).json()[0]
        assert saved["has_password"] is True
        assert {"password", "storage"}.isdisjoint(saved)
        assert credentials["password"] not in str(saved)
        assert (await c.post("/api/accounts", json=credentials)).status_code == 409
        assert not c.cookies
    raw = (tmp_path / "accounts.sqlite3").read_bytes()
    assert credentials["password"].encode() not in raw
    assert b"sensitive-cookie" not in raw and b"SAMPLE01" not in raw
    store = Store(tmp_path)
    assert store.accounts[r.json()["id"]].password == credentials["password"]
    store.close()
    monkeypatch.setenv("ENCRYPTION_KEY", Fernet.generate_key().decode())
    with pytest.raises(ValueError, match="无法解密"):
        Store(tmp_path)


async def test_upgrade_keeps_data_and_accepts_proxy_origin(snapshot, tmp_path, monkeypatch):
    store = Store(tmp_path)
    existing = Account("SAMPLE01", password="stored-password")
    store.save(existing)
    store.close()
    (tmp_path / "admin-token").write_text("old")
    monkeypatch.setenv("ADMIN_PASSWORD", "old")
    monkeypatch.setenv("TLS_MODE", "auto")
    app = create_app(tmp_path, FakePortal(snapshot), schedule=False)
    async with (
        app.router.lifespan_context(app),
        httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as c,
    ):
        result = await c.get("/api/accounts")
        assert result.json()[0]["id"] == existing.id
        assert existing.password not in result.text
        headers = {"X-Qoder-UI": "1", "Origin": "https://test"}
        updated = await c.put(
            f"/api/accounts/{existing.id}", headers=headers, json={"label": "updated"}
        )
        assert updated.json()["label"] == "updated"
        assert not c.cookies
    assert (tmp_path / "admin-token").read_text() == "old"
    assert not (tmp_path / "tls").exists()
