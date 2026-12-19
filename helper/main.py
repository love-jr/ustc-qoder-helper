"""Single-admin, same-origin JSON API and locally hosted dashboard."""

import asyncio
import hmac
import os
import secrets
import time
from collections import deque
from contextlib import asynccontextmanager, suppress
from pathlib import Path

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import FileResponse, JSONResponse
from fastapi.staticfiles import StaticFiles
from pydantic import BaseModel, ConfigDict, Field, SecretStr

from .browser import Portal
from .service import ActionError, Helper
from .store import Store

STATIC = Path(__file__).with_name("static")
COOKIE = "qoder_admin"
TTL = 12 * 3600


class Input(BaseModel):
    model_config = ConfigDict(extra="forbid", hide_input_in_errors=True, allow_inf_nan=False)


class Login(Input):
    password: SecretStr = Field(max_length=1024)


class Settings(Input):
    label: str = Field(default="", max_length=32)
    threshold: float = Field(default=85, ge=0, le=100)
    interval: int = Field(default=15, ge=5, le=1440)
    enabled: bool = True
    auto_daily: bool = False
    auto_checkin: bool = False
    follow_site: bool = True


class Credentials(Input):
    password: SecretStr = Field(min_length=1, max_length=256)
    remember: bool = True


class CreateAccount(Settings, Credentials):
    username: str = Field(pattern=r"^[A-Za-z0-9._-]{3,64}$")


class Verify(Input):
    pin: SecretStr = Field(min_length=4, max_length=10)
    trust: bool = False


class Claim(Input):
    task: str = Field(min_length=1, max_length=128)
    period: str = Field(min_length=1, max_length=64)


def error(message: str, code: int):
    return JSONResponse({"error": message}, status_code=code)


def create_app(directory: Path | None = None, portal=None, schedule=True):
    sessions: dict[str, float] = {}
    failures: deque[float] = deque()

    @asynccontextmanager
    async def lifespan(app):
        nonlocal helper
        store = Store(directory or Path(os.getenv("DATA_DIR", "data")))
        helper = Helper(store, portal or Portal())
        app.state.helper = helper
        worker = asyncio.create_task(helper.worker()) if schedule else None
        try:
            yield
        finally:
            if worker:
                worker.cancel()
                with suppress(asyncio.CancelledError):
                    await worker
            await helper.close()
            store.close()
            sessions.clear()

    helper: Helper | None = None
    app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)

    @app.exception_handler(RequestValidationError)
    async def invalid_input(request, exc):
        return error("输入不合法，请检查各字段的格式和范围", 422)

    @app.exception_handler(ActionError)
    async def action_error(request, exc):
        return error(str(exc), exc.code)

    @app.middleware("http")
    async def security(request: Request, call_next):
        if request.url.path.startswith("/api/"):
            if request.method != "GET":
                origin = request.headers.get("origin", "")
                host = request.headers.get("host")
                if (
                    request.headers.get("x-qoder-ui") != "1"
                    or origin
                    and origin not in (f"https://{host}", f"http://{host}")
                ):
                    return error("请从同一站点操作", 403)
                if request.headers.get("content-type", "").split(";")[0] != "application/json":
                    return error("仅支持 JSON", 415)
                length = request.headers.get("content-length", "")
                if not length.isdigit() or int(length) > 8192:
                    return error("请求大小不符合限制", 413)
            if request.url.path != "/api/login":
                token = request.cookies.get(COOKIE, "")
                if sessions.get(token, 0) <= time.monotonic():
                    return error("请登录管理面板", 401)
        response = await call_next(request)
        response.headers.update(
            {
                "Cache-Control": "no-store",
                "Content-Security-Policy": (
                    "default-src 'self'; object-src 'none'; base-uri 'none'; "
                    "frame-ancestors 'none'; form-action 'self'; connect-src 'self'"
                ),
                "X-Content-Type-Options": "nosniff",
                "Referrer-Policy": "no-referrer",
                "X-Frame-Options": "DENY",
            }
        )
        return response

    @app.get("/healthz")
    async def health():
        return {"ok": True}

    @app.post("/api/login")
    async def login(body: Login, request: Request):
        now = time.monotonic()
        while failures and now - failures[0] > 60:
            failures.popleft()
        if len(failures) >= 8:
            return error("尝试次数过多，请稍后再试", 429)
        if not hmac.compare_digest(
            body.password.get_secret_value().encode(), helper.store.admin.encode()
        ):
            failures.append(now)
            return error("管理口令不正确", 401)
        failures.clear()
        for key, expires in list(sessions.items()):
            if expires <= now:
                sessions.pop(key)
        if len(sessions) >= 32:
            sessions.pop(next(iter(sessions)))
        token = secrets.token_urlsafe(32)
        sessions[token] = now + TTL
        response = JSONResponse({"ok": True})
        secure = request.url.scheme == "https" or request.headers.get("origin", "").startswith(
            "https://"
        )
        response.set_cookie(
            COOKIE, token, max_age=TTL, httponly=True, secure=secure, samesite="strict"
        )
        return response

    @app.post("/api/logout")
    async def logout(request: Request):
        sessions.pop(request.cookies[COOKIE], None)
        response = JSONResponse({"ok": True})
        response.delete_cookie(COOKIE)
        return response

    @app.get("/api/accounts")
    async def accounts():
        return [helper.view(a) for a in helper.store.accounts.values()]

    @app.post("/api/accounts")
    async def add(body: CreateAccount):
        settings = body.model_dump(include=set(Settings.model_fields))
        return await helper.add(
            body.username.upper(), body.password.get_secret_value(), body.remember, settings
        )

    @app.put("/api/accounts/{aid}")
    async def update(aid: str, body: Settings):
        return await helper.update(aid, body.model_dump())

    @app.delete("/api/accounts/{aid}")
    async def delete(aid: str):
        return await helper.delete(aid)

    @app.post("/api/accounts/{aid}/login")
    async def relogin(aid: str, body: Credentials):
        return await helper.sync(aid, credentials=(body.password.get_secret_value(), body.remember))

    @app.post("/api/accounts/{aid}/forget")
    async def forget(aid: str):
        return await helper.forget_password(aid)

    @app.post("/api/accounts/{aid}/sync")
    async def sync(aid: str):
        return await helper.sync(aid)

    @app.post("/api/accounts/{aid}/sms")
    async def sms(aid: str):
        return await helper.send_sms(aid)

    @app.post("/api/accounts/{aid}/verify")
    async def verify(aid: str, body: Verify):
        pin = body.pin.get_secret_value()
        if not pin.isascii() or not pin.isdigit():
            return error("请输入数字验证码", 422)
        return await helper.sync(aid, verification=(pin, body.trust))

    @app.post("/api/accounts/{aid}/claim")
    async def claim(aid: str, body: Claim):
        return await helper.sync(aid, claim=(body.task, body.period))

    @app.get("/")
    async def index():
        return FileResponse(STATIC / "index.html")

    app.mount("/static", StaticFiles(directory=STATIC), name="static")
    return app


app = create_app()
