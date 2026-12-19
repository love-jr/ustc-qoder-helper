"""Optional offline UI test. Run with Python and Playwright, no Go process required."""

import os
import sys
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

STATIC = Path(__file__).resolve().parents[1] / "helper" / "static"
ROOT = "http://127.0.0.1/"


def smoke(browser):
    page = browser.new_page(viewport={"width": 390, "height": 820}, service_workers="block")
    page.set_default_timeout(6000)
    errors = []
    page.on("pageerror", lambda error: errors.append(error.name))
    account = {}
    changes = []

    def respond(route):
        req = route.request
        path = urlsplit(req.url).path
        if not req.url.startswith(ROOT):
            errors.append("unexpected network request")
            return route.abort()
        if path == "/":
            return route.fulfill(path=STATIC / "index.html")
        if path in {"/static/app.js", "/static/style.css", "/static/logo.svg"}:
            return route.fulfill(path=STATIC / Path(path).name)
        if req.method == "GET" and path == "/api/accounts":
            return route.fulfill(json=[account] if account else [])
        body = req.post_data_json
        assert req.headers.get("x-qoder-ui") == "1"
        if path == "/api/accounts" and req.method == "POST":
            assert body.pop("password") == "test-only"
            account.update(
                body,
                id="first",
                has_password=body.pop("remember"),
                state="otp",
                message="需要短信验证",
                snapshot=None,
                events=[],
            )
        elif path == "/api/accounts/first/sms":
            account.update(message="已请求短信验证码", sms_wait=60)
        elif path == "/api/accounts/first/verify":
            assert body == {"pin": "123456", "trust": True}
            account.update(state="online", message="已同步", checked_at=1, next_check=901)
            account["snapshot"] = {
                "quota": {
                    "mode": "exact",
                    "rate": "90",
                    "used": "900",
                    "total": "1000",
                    "met": True,
                },
                "tasks": [
                    {
                        "id": cat,
                        "category": cat,
                        "title": title,
                        "amount": "+1,000",
                        "period": "mock",
                        "description": "示例任务",
                        "done": True,
                        "can_claim": True,
                    }
                    for cat, title in [
                        ("daily", "每日任务"),
                        ("monthly", "每月任务"),
                        ("invite", "悬赏任务"),
                    ]
                ],
            }
        elif path == "/api/accounts/first" and req.method == "PUT":
            assert not {"password", "username", "remember"} & body.keys()
            account.update(body)
        elif path == "/api/accounts/first/claim":
            assert body == {"task": "invite", "period": "mock"}
            account["snapshot"]["tasks"][-1].update(claimed=True, can_claim=False)
        else:
            errors.append("unexpected API request")
            return route.abort()
        changes.append(path)
        return route.fulfill(json=account)

    def no_overflow():
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
        for box in page.locator("dialog[open], dialog[open] .content").all():
            assert box.evaluate("d => d.scrollWidth <= d.clientWidth")

    page.route("**/*", respond)
    page.goto(ROOT)
    page.click("main [data-do=add]")
    page.fill("dialog [name=username]", "demo01")
    password = page.locator("#ustc-password")
    reveal = page.locator("[data-do=reveal]")
    expect(password).to_have_attribute("type", "password")
    password.fill("test-only")
    reveal.click()
    expect(password).to_have_attribute("type", "text")
    reveal.click()
    expect(password).to_have_attribute("type", "password")

    daily = page.locator("[name=auto_daily]")
    monthly = page.locator("[name=auto_monthly]")
    invite = page.locator("[name=auto_invite]")
    for option in [daily, monthly, invite, page.locator("[name=auto_checkin]")]:
        expect(option).not_to_be_checked()
    no_overflow()
    monthly.check()
    submit = page.locator("dialog footer .primary")
    submit.click()
    expect(page.locator("dialog h2")).to_have_text("短信验证")
    expect(password).to_have_count(0)
    assert account["auto_monthly"] and account["auto_invite"] is False
    assert changes == ["/api/accounts"]
    page.click("[data-do=sms]")
    expect(page.locator("dialog small")).to_contain_text("已请求")
    page.fill("dialog [name=pin]", "123456")
    page.check("dialog [name=trust]")
    submit.click()
    summary = page.locator(".mobile-summary")
    expect(summary).to_be_visible()
    expect(summary).to_have_text("自动领取 · 每月")
    no_overflow()

    settings = page.locator("main [data-do=settings]")
    settings.click()
    no_overflow()
    expect(monthly).to_be_checked()
    expect(invite).not_to_be_checked()
    monthly.uncheck()
    invite.check()
    submit.click()
    expect(summary).to_have_text("自动领取 · 悬赏")
    page.reload()
    expect(summary).to_have_text("自动领取 · 悬赏")
    assert account["auto_invite"] and not account["auto_monthly"] and not account["auto_daily"]
    page.click("[data-do=filter][data-value=invite]")
    page.click("main [data-do=claim]")
    expect(page.locator("dialog")).to_contain_text("分次发放")
    submit.click()
    expect(page.locator(".task>.chip")).to_contain_text("已领取")
    page.set_viewport_size({"width": 1366, "height": 768})
    rules = page.locator(".rules")
    expect(rules).to_be_visible()
    expect(rules).to_contain_text("每月任务 手动领取")
    expect(rules).to_contain_text("悬赏任务 自动领取")
    settings.click()
    expect(invite).to_be_checked()
    monthly.check()
    page.uncheck("[name=enabled]")
    submit.click()
    expect(rules).to_contain_text("每月任务 已暂停")
    expect(rules).to_contain_text("悬赏任务 已暂停")
    settings.click()
    expect(page.locator("dialog")).to_contain_text("已加密保存密码")
    no_overflow()
    page.click("dialog [data-do=login]")
    expect(password).to_have_value("")
    expect(password).to_have_attribute("type", "password")
    expect(reveal).to_have_count(0)
    password.fill("discard-this")
    page.keyboard.press("Escape")
    expect(password).to_have_count(0)
    assert changes == ["/api/accounts"] + [
        "/api/accounts/first" + suffix for suffix in ["/sms", "/verify", "", "/claim", ""]
    ]
    assert not errors
    page.close()


if __name__ == "__main__":
    with sync_playwright() as pw:
        channel = os.getenv("BROWSER_CHANNEL") or ("msedge" if sys.platform == "win32" else None)
        chromium = pw.chromium.launch(channel=channel)
        smoke(chromium)
        chromium.close()
        print("WebUI smoke test passed")
