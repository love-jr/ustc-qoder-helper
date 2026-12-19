"""Fields used by the university's interactive password and SMS forms."""

import base64
from dataclasses import dataclass

from bs4 import BeautifulSoup
from cryptography.hazmat.primitives import padding
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes

CAS = "https://id.ustc.edu.cn"
LOGIN = CAS + "/cas/login"
SMS_API = CAS + "/cas/api/protected/sms/"


class LoginRequired(Exception):
    """Pause scheduled logins until the user takes action."""


class VerificationRequired(Exception):
    """Keep this account's HTTP session open for an interactive challenge."""


class PortalError(Exception):
    """Only user-safe messages, never request URLs, response bodies or secrets."""


def field(page: BeautifulSoup, key: str) -> str:
    node = page.find(id=key)
    return node.get_text(strip=True) if node else ""


def _encode(key: bytes, value: str) -> str:
    # The university form expects Base64(AES-ECB(PKCS7(UTF-8))). TLS is mandatory.
    padder = padding.PKCS7(128).padder()
    data = padder.update(value.encode()) + padder.finalize()
    encryptor = Cipher(algorithms.AES(key), modes.ECB()).encryptor()
    return base64.b64encode(encryptor.update(data) + encryptor.finalize()).decode("ascii")


def password_form(page: BeautifulSoup, username: str, password: str) -> dict:
    if field(page, "login-error-code") or field(page, "login-error-msg"):
        raise LoginRequired("统一认证未通过，请在官网确认登录要求")
    if (
        field(page, "current-login-type") != "UsernamePassword"
        or field(page, "login-rule-type") not in ("", "normal")
        or field(page, "sso-second")
        or field(page, "captcha-url")
        or field(page, "recaptchaVendor") not in ("", "system")
    ):
        raise LoginRequired("统一认证需要额外验证，请先在官网处理")
    flow = field(page, "login-page-flowkey")
    encoded_key = field(page, "login-croypto")
    try:
        key = base64.b64decode(encoded_key, validate=True)
    except ValueError:
        key = b""
    if len(key) != 16 or not flow:
        raise LoginRequired("未识别统一认证登录表单，请在官网确认")
    if not password:
        raise LoginRequired("会话已失效，请输入统一认证密码")
    form = {
        "username": username,
        "type": "UsernamePassword",
        "_eventId": "submit",
        "geolocation": "",
        "execution": flow,
        "captcha_code": "",
        "croypto": encoded_key,
        "password": _encode(key, password),
        "captcha_payload": _encode(key, "{}"),
    }
    if field(page, "riskSystemSwitch") == "USTC":
        # Report that this HTTP client cannot provide browser device data.
        # The identity provider decides whether additional verification is needed.
        form.update(
            risk_payload=_encode(key, '{"error":true}'),
            targetSystem=field(page, "targetSystem"),
            siteId=field(page, "siteId"),
            riskEngine="true",
        )
    return form


@dataclass(repr=False)
class SmsChallenge:
    execution: str
    phone: str
    object_id: str

    @classmethod
    def from_page(cls, page: BeautifulSoup):
        flow = field(page, "login-page-flowkey")
        method = field(page, "current-login-type")
        second = field(page, "second-auth-user-id") or field(page, "sso-second")
        sms = page.select_one("#secondSmsLoginForm") or method == "smsLogin"
        if second and page.find(string=lambda value: value and value.strip() == "smsLogin"):
            sms = True
        phone = field(page, "phone-number")
        object_id = field(page, "user-object-id")
        if not flow or not (phone or object_id) or not (sms or (second and phone)):
            return None
        if field(page, "captcha-url") or method in ("otpLogin", "webauthn"):
            raise LoginRequired("统一认证要求其他验证方式，请在官网处理")
        return cls(flow, phone, object_id)

    def form(self, pin: str, trust: bool) -> dict:
        return {
            "username": self.phone,
            "password": pin,
            "type": "smsLogin",
            "_eventId": "submit",
            "geolocation": "",
            "execution": self.execution,
            "captcha_code": "",
            "trustDevice": "true" if trust else "false",
        }
