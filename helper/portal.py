"""Per-account HTTP sessions for TokenWorks. Only follow the known campus login flow."""

import time
from http.cookiejar import Cookie
from urllib.parse import urljoin

import httpx
from bs4 import BeautifulSoup

from .board import parse_board
from .cas import (
    CAS,
    LOGIN,
    SMS_API,
    LoginRequired,
    PortalError,
    SmsChallenge,
    VerificationRequired,
    password_form,
)
from .store import Account

SITE = "https://tokenworks.ustc.edu.cn"
HOME = SITE + "/qoder/"
AUTH = HOME + "auth/login"
CALLBACK = HOME + "auth/callback"
OIDC = CAS + "/oidc/callback"
OTP_TTL = 600
ROUTES = {
    HOME,
    AUTH,
    CALLBACK,
    LOGIN,
    OIDC,
    CAS + "/oidc/authorize",
    CAS + "/cas/oidc/authorize",
    CAS + "/cas/oauth2.0/callbackAuthorize",
}
COOKIE_HOSTS = {httpx.URL(url).host for url in (SITE, CAS)}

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


def _route(url: httpx.URL) -> str:
    name = str(url.copy_with(query=None, fragment=None))
    if name not in ROUTES:
        raise LoginRequired("登录跳转地址未识别，已停止请求，请在官网确认")
    return name


def _load_cookies(client: httpx.AsyncClient, storage: dict):
    # Accept cookies from the previous browser-based releases as well as HTTP sessions.
    for item in storage.get("cookies", []):
        domain = item.get("domain", "")
        if domain.lstrip(".") not in COOKIE_HOSTS:
            continue
        expires = int(item.get("expires") or -1)
        if 0 <= expires <= time.time():
            continue
        client.cookies.jar.set_cookie(
            Cookie(
                version=0,
                name=item["name"],
                value=item["value"],
                port=None,
                port_specified=False,
                domain=domain,
                domain_specified=domain.startswith("."),
                domain_initial_dot=domain.startswith("."),
                path=item.get("path") or "/",
                path_specified=True,
                secure=True,
                expires=expires if expires > 0 else None,
                discard=expires < 0,
                comment=None,
                comment_url=None,
                rest={},
            )
        )


class Portal:
    def __init__(self, transport=None):
        self.transport = transport

    async def session(self, account: Account) -> "Session":
        client = httpx.AsyncClient(
            headers={
                "User-Agent": "USTC-Qoder-Helper/0.4 (HTTP client)",
                "Accept-Language": "zh-CN,zh;q=0.9",
            },
            transport=self.transport,
            timeout=25,
            follow_redirects=False,
            trust_env=False,
        )
        try:
            _load_cookies(client, account.storage)
            return Session(client)
        except Exception:
            await client.aclose()
            raise

    async def close(self):
        # Each session owns its own client. There is no shared credential or cookie state.
        pass


class Session:
    def __init__(self, client: httpx.AsyncClient):
        self.client = client
        self.deadline = 0
        self.sent_at = 0
        self.sms_interval = 60
        self.tries = 0
        self.challenge: SmsChallenge | None = None
        self.referrer = ""
        self.board = ""

    async def close(self):
        self.challenge = None
        self.board = self.referrer = ""
        self.client.cookies.clear()
        await self.client.aclose()

    async def persist(self, account: Account):
        account.storage = {
            "cookies": [
                {
                    "name": cookie.name,
                    "value": cookie.value,
                    "domain": cookie.domain,
                    "path": cookie.path,
                    "expires": cookie.expires or -1,
                    "secure": True,
                    "httpOnly": True,
                    "sameSite": "Lax",
                }
                for cookie in self.client.cookies.jar
                if cookie.domain.lstrip(".") in COOKIE_HOSTS and not cookie.is_expired()
            ],
            "origins": [],
        }

    async def _navigate(self, start: str, data: dict | None = None) -> httpx.Response:
        url = httpx.URL(start)
        for _ in range(12):
            route = _route(url)
            if data is not None:
                if str(url) != LOGIN:
                    raise LoginRequired("无效的认证表单地址")
                response = await self.client.post(
                    url, data=data, headers={"Origin": CAS, "Referer": self.referrer}
                )
                data = None
            else:
                response = await self.client.get(url)
            if response.is_redirect:
                next_request = response.next_request
                if next_request is None or next_request.method != "GET":
                    raise LoginRequired("登录重定向异常，已停止提交")
                url = next_request.url
                continue
            if response.status_code != 200:
                if response.status_code in (401, 403, 429):
                    raise LoginRequired("访问受限，请在官网确认登录状态后再试")
                raise PortalError("校园服务暂时不可用，请稍后重试")
            if route == OIDC:
                # The identity provider finishes its redirect using an HTML refresh.
                page = BeautifulSoup(response.text, "html.parser")
                tag = page.select_one('meta[http-equiv="refresh" i]')
                content = tag.get("content", "") if tag else ""
                _, _, dest = content.partition(";")
                name, _, value = dest.strip().partition("=")
                try:
                    url = httpx.URL(urljoin(str(response.url), value.strip().strip("'\"")))
                except (httpx.InvalidURL, ValueError):
                    raise LoginRequired("统一认证返回地址异常") from None
                if name.strip().lower() != "url" or _route(url) != CALLBACK:
                    raise LoginRequired("统一认证返回地址异常")
                continue
            return response
        raise LoginRequired("统一认证重定向次数过多，请在官网确认")

    def _board(self, response: httpx.Response) -> bool:
        if _route(response.url) != HOME:
            return False
        page = BeautifulSoup(response.text, "html.parser")
        if page.select_one('a[href="/qoder/auth/login"]'):
            return False
        self.board = response.text
        return True

    def _pending(self, response: httpx.Response) -> bool:
        if _route(response.url) != LOGIN:
            return False
        challenge = SmsChallenge.from_page(BeautifulSoup(response.text, "html.parser"))
        if challenge is None:
            return False
        self.referrer = str(response.url)
        self.challenge = challenge
        return True

    async def open(self, account: Account, password: str = ""):
        response = await self._navigate(HOME)
        if self._board(response):
            return
        if _route(response.url) == HOME:
            response = await self._navigate(AUTH)
            if self._board(response):
                return
        if _route(response.url) != LOGIN:
            raise LoginRequired("未识别统一认证页面，请在官网确认")
        if not self._pending(response):
            self.referrer = str(response.url)
            form = password_form(
                BeautifulSoup(response.text, "html.parser"), account.username, password
            )
            try:
                response = await self._navigate(LOGIN, form)
            except (httpx.HTTPError, PortalError):
                raise LoginRequired("本次认证结果未知，请稍后手动同步") from None
            if self._board(response):
                return
            if not self._pending(response):
                raise LoginRequired("统一认证未通过或需要额外验证，请在官网确认后再试")
        self.deadline = time.monotonic() + OTP_TTL
        raise VerificationRequired()

    def _active_sms(self) -> SmsChallenge:
        if self.challenge is None or time.monotonic() >= self.deadline:
            raise LoginRequired("验证已过期，请重新同步")
        return self.challenge

    async def _sms_request(self, action: str, data: dict) -> dict:
        response = await self.client.post(
            SMS_API + action, json=data, headers={"Origin": CAS, "Referer": self.referrer}
        )
        if response.status_code != 200:
            raise LoginRequired("短信验证服务不可用，请在官网确认登录状态")
        try:
            result = response.json()
        except ValueError:
            result = None
        if not isinstance(result, dict) or "code" not in result:
            raise LoginRequired("短信验证接口响应未识别，请在官网确认")
        return result

    async def send_sms(self):
        challenge = self._active_sms()
        if self.sent_at and time.monotonic() - self.sent_at < self.sms_interval:
            raise PortalError("请稍后再获取验证码")
        if not challenge.phone or "*" in challenge.phone:
            if not challenge.object_id:
                raise LoginRequired("未识别绑定手机号，请在官网确认")
            info = await self._sms_request(
                "getPhoneNumberByUserId", {"userId": challenge.object_id}
            )
            detail = info.get("data")
            phone = detail.get("tel") if isinstance(detail, dict) else None
            if info["code"] != 200 or not isinstance(phone, str) or not phone or "*" in phone:
                raise LoginRequired("无法读取本次认证的绑定手机号，请在官网确认")
            challenge.phone = phone
        # Only called on the user's explicit request. Don't resend on a timeout.
        self.sent_at = time.monotonic()
        result = await self._sms_request(
            "publicNoToken/sendSmsCode", {"phone": challenge.phone, "businessNo": "0008"}
        )
        if result["code"] != 200:
            raise PortalError("学校未确认短信发送，请稍后再试或在官网确认")
        info = result.get("data")
        if isinstance(info, dict) and str(info.get("sendInterval", "")).isdigit():
            self.sms_interval = max(60, min(OTP_TTL, int(info["sendInterval"])))

    async def verify(self, pin: str, trust: bool):
        challenge = self._active_sms()
        if not self.sent_at:
            raise PortalError("请先获取短信验证码")
        if self.tries >= 3:
            raise LoginRequired("验证尝试次数过多，请重新同步")
        self.tries += 1
        result = await self._sms_request(
            "checkToken",
            {"phone": challenge.phone, "token": pin, "delete": False, "trustDevice": trust},
        )
        if result["code"] != 200:
            raise PortalError("验证码未通过，请核对或重新获取")
        response = await self._navigate(LOGIN, challenge.form(pin, trust))
        if self._board(response):
            self.challenge = None
            return
        if self._pending(response):
            raise PortalError("短信验证未完成，请重新检查验证码")
        raise LoginRequired("统一认证未完成，请在官网确认后重新同步")

    async def read_board(self, refresh=False):
        if refresh and not self._board(await self._navigate(HOME)):
            raise LoginRequired("会话已过期，请重新同步")
        if not self.board:
            raise LoginRequired("未能进入任务看板")
        return parse_board(self.board)

    async def claim(self, task_id: str) -> dict:
        page = BeautifulSoup(self.board, "html.parser")
        forms = page.find_all("form", attrs={"data-task": task_id})
        if len(forms) != 1:
            raise PortalError("领取表单已变更，请刷新")
        button = forms[0].select_one("button[type=submit], button:not([type])")
        token = forms[0].select_one("input[name=csrf]")
        if (
            not button
            or button.has_attr("disabled")
            or button.get("aria-disabled") == "true"
            or not token
            or not token.get("value")
        ):
            raise PortalError("领取入口不可用，请刷新")
        response = await self.client.post(
            HOME + "api/claim",
            data={"task_id": task_id, "csrf": token["value"]},
            headers={"Origin": SITE, "Referer": HOME},
        )
        if not response.is_success and not response.is_client_error:
            raise PortalError("领取结果未知，请核实")
        try:
            data = response.json()
        except ValueError:
            raise PortalError("官网响应格式无法识别") from None
        if not isinstance(data, dict):
            raise PortalError("官网响应格式无法识别")
        if response.is_success and data.get("ok") is True:
            amount = str(data.get("amount", ""))
            return {
                "ok": True,
                "amount": int(amount) if amount.isdecimal() and len(amount) <= 9 else None,
            }
        reason = data.get("reason")
        if data.get("ok") is False and isinstance(reason, str) and reason in REJECTIONS:
            return {"ok": False, "reason": REJECTIONS[reason]}
        raise PortalError("官网未明确返回领取结果")
