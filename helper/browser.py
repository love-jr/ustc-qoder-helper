"""Drive the official sign-in flow. Each account has an isolated browser context."""

import asyncio
import os
import re
import sys
import time
from urllib.parse import urlsplit

from playwright.async_api import Browser, BrowserContext, Page, Route, async_playwright
from playwright.async_api import Error as BrowserError

from .board import parse_board
from .store import Account

SITE = "https://tokenworks.ustc.edu.cn"
HOME = SITE + "/qoder/"
CAS = "https://id.ustc.edu.cn"
SMS = "#secondSmsLoginForm"
OTP_TTL = 600

# These are explicit rejections. Do not replay an ambiguous failure or duplicate.
REJECTIONS = {
    "not_done": "官网暂未查到任务完成记录",
    "unavailable": "任务核验服务暂时不可用",
    "task_already_claimed": "官网提示已经领过",
    "checked_in_today": "今天已签到",
    "slots_gone": "今日名额已用尽",
    "qoder_error": "官网发放失败，额度未改变",
    "qoder_unavailable": "额度服务暂时不可用",
    "person_cap": "已达到个人额度上限",
    "pool_frozen": "共享池暂停发放",
    "daily_limit": "今日额度已发完",
    "no_cycle": "当前未开放领取",
    "budget_spent": "本批额度已用尽",
    "csrf": "官网页面已过期",
}


class LoginRequired(Exception):
    """A user action is needed before this account may be polled again."""


class VerificationRequired(Exception):
    """Keep this page alive until the user verifies the SMS code."""


class PortalError(Exception):
    """Only user-safe messages, never browser exception text or page URLs."""


def origin(url: str) -> str:
    parsed = urlsplit(url)
    return f"{parsed.scheme}://{parsed.netloc}"


async def navigation_guard(route: Route):
    if route.request.is_navigation_request() and origin(route.request.url) not in (SITE, CAS):
        await route.abort()
    else:
        await route.continue_()


class Portal:
    def __init__(self):
        self.driver = None
        self.browser: Browser | None = None
        self._lock = asyncio.Lock()

    async def session(self, account: Account) -> "Session":
        async with self._lock:
            if not self.driver:
                self.driver = await async_playwright().start()
            if not self.browser or not self.browser.is_connected():
                channel = os.getenv("BROWSER_CHANNEL") or (
                    "msedge" if sys.platform == "win32" else None
                )
                self.browser = await self.driver.chromium.launch(headless=True, channel=channel)
            context = await self.browser.new_context(
                locale="zh-CN",
                timezone_id="Asia/Shanghai",
                storage_state=account.storage or None,
                service_workers="block",
            )
        try:
            context.set_default_timeout(12000)
            context.set_default_navigation_timeout(30000)
            await context.route("**/*", navigation_guard)
            return Session(context, await context.new_page())
        except BaseException:
            await context.close()
            raise

    async def close(self):
        if self.browser:
            await self.browser.close()
        if self.driver:
            await self.driver.stop()


class Session:
    def __init__(self, context: BrowserContext, page: Page):
        self.context, self.page = context, page
        self.deadline = 0
        self.sent_at = 0
        self.tries = 0

    async def close(self):
        try:
            await self.context.close()
        except BrowserError:
            pass

    async def persist(self, account: Account):
        account.storage = await self.context.storage_state(indexed_db=True)

    async def _home(self) -> bool:
        return (
            origin(self.page.url) == SITE
            and urlsplit(self.page.url).path == "/qoder/"
            and await self.page.locator("body").count() > 0
        )

    async def _wait(self, *, initial=False, verifying=False):
        """Wait through redirects, including a CAS session that needs no password."""
        page = self.page
        start = time.monotonic()
        while time.monotonic() - start < 25:
            try:
                if await self._home():
                    if await page.locator('a[href="/qoder/auth/login"]').count():
                        raise LoginRequired("统一认证未能建立会话，请重新登录")
                    await page.wait_for_load_state("domcontentloaded")
                    return
                if origin(page.url) == CAS:
                    if await page.locator(SMS).is_visible():
                        if not verifying:
                            self.deadline = time.monotonic() + OTP_TTL
                            raise VerificationRequired()
                        if time.monotonic() - start > 5:
                            raise PortalError("验证未通过，请检查短信验证码或重新获取")
                    if await page.locator("#nameInput").is_visible():
                        if initial:
                            return
                        if time.monotonic() - start > 6:
                            raise LoginRequired(
                                "统一认证未通过，请检查账号密码或在官网确认登录要求"
                            )
            except BrowserError:
                if page.is_closed():
                    break
            await asyncio.sleep(0.25)
        raise LoginRequired("认证超时或出现额外验证，请在官网检查后重试")

    async def open(self, account: Account, password: str = ""):
        page = self.page
        response = await page.goto(HOME, wait_until="domcontentloaded")
        if not response or response.status >= 500:
            raise PortalError("词元工坊暂时不可用")
        if await self._home() and await page.locator('a[href="/qoder/auth/login"]').count():
            await page.goto(HOME + "auth/login", wait_until="domcontentloaded")
        await self._wait(initial=True)
        if await self._home():
            return
        if origin(page.url) != CAS or not await page.locator("#nameInput").is_visible():
            raise LoginRequired("未识别的身份认证页面")
        if not password:
            raise LoginRequired("会话已失效，请输入统一认证密码")
        tip = page.locator("button.rba-ok")
        if await tip.is_visible():
            await tip.click()
        await page.locator("#nameInput").fill(account.username)
        if origin(page.url) != CAS:
            raise LoginRequired("认证地址发生变化，已停止登录")
        await page.locator('input[type="password"]:visible').fill(password)
        await page.locator("#submitBtn").click()
        await self._wait()

    async def _sms_form(self):
        if (
            time.monotonic() >= self.deadline
            or self.page.is_closed()
            or origin(self.page.url) != CAS
            or not await self.page.locator(SMS).is_visible()
        ):
            raise LoginRequired("验证已过期，请重新登录")
        return self.page.locator(SMS)

    async def send_sms(self):
        form = await self._sms_form()
        if self.sent_at and time.monotonic() < self.sent_at + 60:
            raise PortalError("请在 60 秒后再获取短信")
        link = form.locator("app-sms-code a").filter(
            has_text=re.compile("获取验证码|重新获取|重新发送")
        )
        if not await link.is_visible():
            raise PortalError("认证中心暂时不允许重新发送，请稍后重试")
        self.sent_at = time.monotonic()
        await link.click()

    async def verify(self, pin: str, trust: bool):
        form = await self._sms_form()
        if self.tries >= 3:
            raise LoginRequired("多次验证未通过，请重新登录")
        self.tries += 1
        checkbox = form.locator("input[type=checkbox]")
        if await checkbox.count():
            await checkbox.set_checked(trust)
        await form.locator("input[name=password]:visible").fill(pin)
        await form.locator("button[type=submit]").click()
        await self._wait(verifying=True)

    async def read_board(self, refresh=False):
        if refresh:
            await self.page.goto(HOME, wait_until="domcontentloaded")
        if not await self._home() or await self.page.locator('a[href="/qoder/auth/login"]').count():
            raise LoginRequired("会话已过期，请重新同步")
        return parse_board(await self.page.content())

    async def claim(self, task_id: str) -> dict:
        """Submit only the exact enabled form in the freshly loaded account context."""
        if not await self._home():
            raise PortalError("页面已过期")
        # task_id has already been matched against a parsed, allowlisted ID.
        form = self.page.locator(f'.task form[data-task="{task_id}"]')
        if await form.count() != 1 or not await form.locator("button").is_enabled():
            raise PortalError("领取按钮不可用")
        csrf = await form.locator("input[name=csrf]").input_value()
        if not csrf:
            raise PortalError("页面缺少验证信息")
        response = await self.context.request.post(
            HOME + "api/claim",
            form={"task_id": task_id, "csrf": csrf},
            headers={"Origin": SITE, "Referer": HOME},
            max_redirects=0,
            timeout=25000,
            max_retries=0,
        )
        data = await response.json()
        if not isinstance(data, dict):
            raise PortalError("官网响应格式无法识别")
        if response.ok and data.get("ok") is True:
            amount = str(data.get("amount", ""))
            return {
                "ok": True,
                "amount": int(amount) if amount.isdecimal() and len(amount) <= 9 else None,
            }
        code = data.get("reason")
        if data.get("ok") is not True and code in REJECTIONS:
            return {"ok": False, "reason": REJECTIONS[code]}
        raise PortalError("官网未返回明确的发放结果")
