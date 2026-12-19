"""Simulated campus responses for HTTP and optional UI tests. No external network."""

import json
from urllib.parse import parse_qs

import httpx
from conftest import card, html

from helper.cas import CAS, LOGIN, SMS_API
from helper.portal import AUTH, CALLBACK, HOME, OIDC, SITE, Portal

FORM = """
<div id="current-login-type">UsernamePassword</div>
<div id="login-rule-type">normal</div>
<div id="login-page-flowkey">form-flow-key</div>
<div id="login-croypto">AAECAwQFBgcICQoLDA0ODw==</div>
<div id="recaptchaVendor">system</div>
<div id="riskSystemSwitch">USTC</div>
<div id="targetSystem">sso</div><div id="siteId">example</div>
"""
SECOND = """
<div id="current-login-type">smsLogin</div>
<div id="second-auth-user-id">DEMO01</div>
<div id="login-page-flowkey">verify-flow-key</div>
<div id="user-object-id">user-for-this-session</div>
"""
LOGIN_LINK = '<a href="/qoder/auth/login">登录</a>'


class Campus:
    def __init__(self, sms=True):
        self.sms = sms
        self.calls = []
        self.claimed = False
        self.portal = Portal(transport=httpx.MockTransport(self.respond))

    def respond(self, request):
        url = str(request.url).split("?", 1)[0]
        if request.method == "GET":
            if url == HOME:
                if "qseat_sid=simulated" not in request.headers.get("cookie", ""):
                    return httpx.Response(200, text=LOGIN_LINK)
                return httpx.Response(
                    200,
                    text=html(
                        cards=card(
                            "wifi",
                            "monthly",
                            "本周期已领取" if self.claimed else "已完成",
                            self.claimed,
                        )
                    ),
                )
            if url == AUTH:
                return httpx.Response(302, headers={"Location": CAS + "/oidc/authorize"})
            if url == CAS + "/oidc/authorize":
                return httpx.Response(302, headers={"Location": "/cas/login?service=portal"})
            if url == LOGIN:
                return httpx.Response(
                    200, text=FORM, headers={"Set-Cookie": "SESSION=test; Path=/; Secure"}
                )
            if url == OIDC:
                return httpx.Response(
                    200,
                    text=(
                        '<meta http-equiv="refresh" content="2;url='
                        + CALLBACK
                        + '?code=example&amp;state=state">'
                    ),
                )
            if url == CALLBACK:
                assert request.url.params["state"] == "state"
                return httpx.Response(
                    302,
                    headers={
                        "Location": HOME,
                        "Set-Cookie": "qseat_sid=simulated; Path=/qoder/; HttpOnly; Secure",
                    },
                )
        assert request.method == "POST"
        if url.startswith(CAS + "/"):
            assert request.headers["Origin"] == CAS
            assert "SESSION=test" in request.headers["cookie"]
        if url.startswith(SMS_API):
            data = json.loads(request.content)
            if url == SMS_API + "getPhoneNumberByUserId":
                assert data == {"userId": "user-for-this-session"}
                return httpx.Response(200, json={"code": 200, "data": {"tel": "test-phone"}})
            if url == SMS_API + "publicNoToken/sendSmsCode":
                assert data == {"businessNo": "0008", "phone": "test-phone"}
                self.calls.append(("sms", True))
                return httpx.Response(200, json={"code": 200, "data": {"sendInterval": 90}})
            if url == SMS_API + "checkToken":
                assert data["phone"] == "test-phone" and data["delete"] is False
                return httpx.Response(200, json={"code": 200 if data["token"] == "123456" else 412})
        body = parse_qs(request.content.decode())
        if url == LOGIN:
            if body["type"] == ["UsernamePassword"]:
                assert body["execution"] == ["form-flow-key"]
                assert body["username"] == ["DEMO01"]
                assert "test-only" not in request.content.decode()
                assert body["password"] == ["2iLLCWQYE0o/taUinzZobg=="]
                assert body["riskEngine"] == ["true"]
                self.calls.append(("password", True))
                if self.sms:
                    return httpx.Response(200, text=SECOND)
            else:
                assert body["type"] == ["smsLogin"] and body["username"] == ["test-phone"]
                assert body["execution"] == ["verify-flow-key"] and body["password"] == ["123456"]
                self.calls.append(("verified", body["trustDevice"] == ["true"]))
            return httpx.Response(302, headers={"Location": OIDC + "?code=test"})
        if url == HOME + "api/claim":
            assert request.headers["Origin"] == SITE
            assert "qseat_sid=simulated" in request.headers["cookie"]
            assert body == {"task_id": ["wifi"], "csrf": ["form-token"]}
            self.claimed = True
            self.calls.append(("claim", True))
            return httpx.Response(200, json={"ok": True, "amount": 1000})
        raise AssertionError("unexpected request")
