import httpx
import pytest
from cryptography.fernet import Fernet
from test_service import FakePortal

from helper.main import create_app
from helper.store import Store


async def test_admin_auth_and_records(snapshot, tmp_path, monkeypatch):
    app = create_app(tmp_path, FakePortal(snapshot), schedule=False)
    async with (
        app.router.lifespan_context(app),
        httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as c,
    ):
        login = {"password": app.state.helper.store.admin}
        assert (await c.get("/healthz")).is_success
        assert (await c.get("/api/accounts")).status_code == 401
        assert (await c.post("/api/login", json=login)).status_code == 403
        c.headers["X-Qoder-UI"] = "1"
        assert (
            await c.post("/api/login", headers={"origin": "https://untrusted.invalid"}, json=login)
        ).status_code == 403
        r = await c.post("/api/login", json=login)
        assert r.is_success and "httponly" in r.headers["set-cookie"].lower()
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
        assert (await c.post("/api/logout", json={})).is_success
        assert (await c.get("/api/accounts")).status_code == 401
    raw = (tmp_path / "accounts.sqlite3").read_bytes()
    assert credentials["password"].encode() not in raw
    assert b"sensitive-cookie" not in raw and b"SAMPLE01" not in raw
    store = Store(tmp_path)
    assert store.accounts[r.json()["id"]].password == credentials["password"]
    store.close()
    monkeypatch.setenv("ENCRYPTION_KEY", Fernet.generate_key().decode())
    with pytest.raises(ValueError, match="无法解密"):
        Store(tmp_path)
