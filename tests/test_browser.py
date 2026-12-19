"""Exercise the real UI, Playwright login, OTP, persisted cookies and form POST on loopback only."""

import asyncio
import json
import os
import socket
import sys
from contextlib import asynccontextmanager, contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Thread
from urllib.parse import parse_qs

import pytest
import uvicorn
from conftest import card, html
from playwright.async_api import async_playwright, expect

from helper import browser
from helper.main import create_app


@contextmanager
def simulated_site(monkeypatch):
    calls = []

    class MockSite(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def reply(self, body="", redirect=None, cookie=None, ctype="text/html"):
            self.send_response(302 if redirect else 200)
            self.send_header("Content-Type", ctype + "; charset=utf-8")
            if redirect:
                self.send_header("Location", redirect)
            if cookie:
                self.send_header("Set-Cookie", cookie + "; Path=/; HttpOnly")
            self.end_headers()
            self.wfile.write(body.encode())

        def do_GET(self):
            if self.path == "/qoder/":
                if "session=simulated" in self.headers.get("cookie", ""):
                    done = any(name == "claim" for name, _ in calls)
                    self.reply(
                        html(
                            cards=card(
                                "wifi", "monthly", "本周期已领取" if done else "已完成", done
                            )
                        )
                    )
                else:
                    self.reply("<a href='/qoder/auth/login'>登录</a>")
            elif self.path == "/qoder/auth/login":
                self.reply(redirect=browser.CAS + "/cas/login")
            elif self.path == "/cas/login":
                self.reply("""<button class=rba-ok>知道了</button>
                    <form method=post action=/login><input id=nameInput name=username>
                    <input name=pw type=password><button id=submitBtn>立即登录</button></form>""")
            elif self.path == "/send":
                calls.append(("sms", True))
                self.reply("ok")
            elif self.path == "/return":
                self.reply(redirect=browser.HOME, cookie="session=simulated")
            else:
                self.send_error(404)

        def do_POST(self):
            body = parse_qs(self.rfile.read(int(self.headers["Content-Length"])).decode())
            if self.path == "/login" and body == {"username": ["DEMO01"], "pw": ["test-only"]}:
                calls.append(("password", True))
                self.reply("""<form id="secondSmsLoginForm" method=post action=/verification>
                    <input type=text name=password>
                    <app-sms-code><a href="#" onclick="fetch('/send');return false">获取验证码</a></app-sms-code>
                    <input type=checkbox name=trust><button type=submit>登录</button></form>""")
            elif self.path == "/verification" and body.get("password") == ["123456"]:
                calls.append(("verified", body.get("trust") == ["on"]))
                self.reply(redirect=browser.SITE + "/return")
            elif (
                self.path == "/qoder/api/claim"
                and "session=simulated" in self.headers.get("cookie", "")
                and body == {"task_id": ["wifi"], "csrf": ["form-token"]}
                and self.headers.get("Origin") == browser.SITE
            ):
                calls.append(("claim", True))
                self.reply(json.dumps({"ok": True, "amount": 1000}), ctype="application/json")
            else:
                self.send_error(400)

    with (
        ThreadingHTTPServer(("127.0.0.1", 0), MockSite) as cas,
        ThreadingHTTPServer(("127.0.0.1", 0), MockSite) as site,
    ):
        monkeypatch.setattr(browser, "SITE", f"http://127.0.0.1:{site.server_port}")
        monkeypatch.setattr(browser, "HOME", browser.SITE + "/qoder/")
        monkeypatch.setattr(browser, "CAS", f"http://127.0.0.1:{cas.server_port}")
        for server in (cas, site):
            Thread(target=server.serve_forever, daemon=True).start()
        try:
            yield calls
        finally:
            cas.shutdown()
            site.shutdown()


@asynccontextmanager
async def serve(app):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        config = uvicorn.Config(app, log_level="error", access_log=False)
        server = uvicorn.Server(config)
        running = asyncio.create_task(server.serve(sockets=[sock]))
        try:
            async with asyncio.timeout(10):
                while not server.started:
                    await asyncio.sleep(0.05)
            yield f"http://127.0.0.1:{sock.getsockname()[1]}"
        finally:
            server.should_exit = True
            await running


@pytest.mark.browser
@pytest.mark.skipif(os.environ.get("RUN_BROWSER_TESTS") != "1", reason="opt-in browser test")
async def test_entire_flow(tmp_path, monkeypatch):
    app = create_app(tmp_path, schedule=False)
    with simulated_site(monkeypatch) as calls:
        async with serve(app) as url, async_playwright() as pw:
            channel = os.getenv("BROWSER_CHANNEL") or (
                "msedge" if sys.platform == "win32" else None
            )
            chromium = await pw.chromium.launch(channel=channel)
            page = await chromium.new_page(viewport={"width": 390, "height": 820})
            page.set_default_timeout(10000)
            errors = []
            page.on("pageerror", lambda error: errors.append(error.name))
            await page.goto(url)
            await expect(page.locator("#signin, [data-do=logout]")).to_have_count(0)
            await expect(page.locator("main h2")).to_have_text("添加第一个科大账号")
            assert not await page.context.cookies()
            await page.click("main [data-do=add]")
            await page.fill("dialog [name=username]", "demo01")
            password = page.locator("#ustc-password")
            reveal = page.locator('[data-do="reveal"]')
            await expect(password).to_have_attribute("type", "password")
            await page.fill("dialog [name=password]", "test-only")
            await reveal.click()
            await expect(password).to_have_attribute("type", "text")
            await reveal.click()
            await expect(password).to_have_attribute("type", "password")
            await reveal.click()
            await page.click("dialog footer .primary")
            await expect(page.locator("dialog h2")).to_have_text("短信验证")
            await expect(password).to_have_count(0)
            assert calls == [("password", True)]
            await page.click("[data-do=sms]")
            await expect(page.locator("dialog small")).to_contain_text("已请求")
            await page.fill("dialog [name=pin]", "123456")
            await page.check("dialog [name=trust]")
            await page.click("dialog footer .primary")
            await page.click("main [data-do=claim]")
            await page.click("dialog footer .primary")
            await expect(page.locator(".task>.chip")).to_contain_text("已领取")
            await page.reload()
            await page.click('main [data-do="settings"]')
            await expect(page.locator("dialog")).to_contain_text("已加密保存密码")
            await expect(reveal).to_have_count(0)
            await page.click('dialog [data-do="login"]')
            await expect(password).to_have_value("")
            await expect(password).to_have_attribute("type", "password")
            await expect(reveal).to_have_count(0)
            await password.fill("discard-this")
            await page.keyboard.press("Escape")
            await expect(password).to_have_count(0)
            assert calls == [("password", True), ("sms", True), ("verified", True), ("claim", True)]
            assert not await page.evaluate("document.documentElement.scrollWidth>innerWidth")
            assert not errors
            await chromium.close()
