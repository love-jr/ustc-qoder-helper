"""Same-origin JSON API and locally hosted dashboard."""

import asyncio
import os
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


class Input(BaseModel):
    model_config = ConfigDict(extra="forbid", hide_input_in_errors=True, allow_inf_nan=False)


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
        if request.url.path.startswith("/api/") and request.method != "GET":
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
