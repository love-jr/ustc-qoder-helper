"""Optional local end-to-end test for the WebUI. The helper itself only uses HTTP."""

import asyncio
import os
import socket
import sys
from contextlib import asynccontextmanager

import pytest
import uvicorn
from campus import Campus

from helper.main import create_app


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
async def test_entire_flow(tmp_path):
    from playwright.async_api import async_playwright, expect

    campus = Campus()
    app = create_app(tmp_path, portal=campus.portal, schedule=False)
    calls = campus.calls
    async with serve(app) as url, async_playwright() as pw:
        channel = os.getenv("BROWSER_CHANNEL") or ("msedge" if sys.platform == "win32" else None)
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
