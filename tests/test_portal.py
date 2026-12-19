import time

import httpx
import pytest
from campus import FORM, LOGIN_LINK, Campus
from conftest import card, html

from helper.cas import LOGIN, LoginRequired, PortalError
from helper.portal import HOME, OIDC, Portal
from helper.service import ActionError, Helper
from helper.store import Account, Store


async def test_password_login_cookie_restore_and_renew(tmp_path):
    host = Campus(sms=False)
    store = Store(tmp_path)
    h = Helper(store, host.portal)
    a = await h.add("DEMO01", "test-only", True, {"auto_daily": True})
    assert a["state"] == "online" and a["snapshot"]["tasks"][0]["id"] == "wifi"
    assert host.calls == [("password", True)]
    await h.close()
    store.close()
    store = Store(tmp_path)
    h = Helper(store, host.portal)
    record = store.accounts[a["id"]]
    assert (await h.sync(a["id"]))["state"] == "online"
    assert len(host.calls) == 1
    for cookie in record.storage["cookies"]:
        cookie["expires"] = int(time.time()) - 1
    record.next_check = 1
    await h.tick()
    assert record.state == "online" and host.calls == [("password", True)] * 2
    assert "simulated" not in str(h.view(record))
    await h.close()
    store.close()


async def test_legacy_storage_and_account_isolation():
    host = Campus()
    saved = {
        "cookies": [
            {
                "name": "qseat_sid",
                "value": "simulated",
                "domain": "tokenworks.ustc.edu.cn",
                "path": "/qoder/",
                "secure": True,
                "expires": -1,
                "httpOnly": True,
                "sameSite": "Lax",
            }
        ],
        "origins": [],
    }
    a = Account("DEMO01", storage=saved)
    b = Account("DEMO02")
    one = await host.portal.session(a)
    two = await host.portal.session(b)
    await one.open(a)
    assert (await one.read_board())["quota"]["mode"] == "exact"
    with pytest.raises(LoginRequired):
        await two.open(b)
    assert not host.calls
    await one.close()
    await two.close()


async def test_interactive_sms_pause_throttle_verify_and_claim(tmp_path):
    host = Campus()
    store = Store(tmp_path)
    h = Helper(store, host.portal)
    a = await h.add("DEMO01", "test-only", False, {"auto_daily": True})
    aid = a["id"]
    assert a["state"] == "otp" and a["next_check"] == 0
    await h.tick()
    assert host.calls == [("password", True)]
    assert (await h.send_sms(aid))["sms_wait"] >= 89
    with pytest.raises(ActionError):
        await h.send_sms(aid)
    incorrect = await h.sync(aid, verification=("000000", False))
    assert incorrect["state"] == "otp" and "000000" not in incorrect["message"]
    result = await h.sync(aid, verification=("123456", True))
    assert result["state"] == "online" and aid not in h.pending
    assert host.calls == [("password", True), ("sms", True), ("verified", True)]
    assert "test-phone" not in str(result) and "test-only" not in str(result)
    assert not result["has_password"]
    task = result["snapshot"]["tasks"][0]
    after = await h.sync(aid, claim=("wifi", task["period"]))
    assert after["snapshot"]["tasks"][0]["claimed"]
    assert host.calls[-1] == ("claim", True)
    await h.close()
    store.close()


@pytest.mark.parametrize(
    "unsafe",
    [
        "http://id.ustc.edu.cn/cas/login",
        "https://id.ustc.edu.cn.other.invalid/cas/login",
        "https://id.ustc.edu.cn@untrusted.invalid/cas/login",
        "https://id.ustc.edu.cn:8443/cas/login",
        HOME + "api/claim",
    ],
)
async def test_redirect_guard(unsafe):
    def respond(req):
        assert str(req.url) == HOME
        return httpx.Response(302, headers={"Location": unsafe})

    account = Account("DEMO01")
    session = await Portal(httpx.MockTransport(respond)).session(account)
    with pytest.raises(LoginRequired):
        await session.open(account, "test-only")
    await session.close()


@pytest.mark.parametrize(
    "scenario", ["captcha", "replay", "outside", "bad_url", "invalid", "timeout"]
)
async def test_stop_on_additional_challenges_or_uncertain_login(scenario, tmp_path):
    attempts = []

    def respond(req):
        if str(req.url) == HOME:
            return httpx.Response(200, text=LOGIN_LINK)
        if str(req.url) == HOME + "auth/login":
            return httpx.Response(302, headers={"Location": LOGIN})
        if str(req.url) == OIDC:
            if scenario == "bad_url":
                return httpx.Response(
                    200, text='<meta http-equiv="refresh" content="1;url=https://[PRIVATE/">'
                )
            return httpx.Response(
                200, text='<meta http-equiv="refresh" content="1;url=https://other.invalid/">'
            )
        assert str(req.url) == LOGIN
        if req.method == "GET":
            page = FORM
            if scenario == "captcha":
                page += '<div id="captcha-url">captcha.png</div>'
            return httpx.Response(200, text=page)
        attempts.append(req.method)
        if scenario == "timeout":
            raise httpx.ReadTimeout("PRIVATE")
        if scenario == "replay":
            return httpx.Response(307, headers={"Location": LOGIN})
        if scenario in ("outside", "bad_url"):
            return httpx.Response(302, headers={"Location": OIDC})
        return httpx.Response(200, text=FORM + '<div id="login-error-code">test-only</div>')

    store = Store(tmp_path)
    h = Helper(store, Portal(httpx.MockTransport(respond)))
    result = await h.add("DEMO01", "test-only", True, {})
    await h.tick()
    assert result["state"] == "login" and result["next_check"] == 0
    assert "PRIVATE" not in str(result) and "test-only" not in str(result)
    assert len(attempts) == (0 if scenario == "captcha" else 1)
    await h.close()
    store.close()


async def test_never_submit_disabled_form_or_follow_claim_redirect():
    posted = []

    def respond(req):
        posted.append(str(req.url))
        return httpx.Response(302, headers={"Location": "https://other.invalid/"})

    session = await Portal(httpx.MockTransport(respond)).session(Account("DEMO01"))
    session.board = html(cards=card(disabled=True))
    with pytest.raises(PortalError):
        await session.claim("card")
    assert not posted
    session.board = html()
    with pytest.raises(PortalError):
        await session.claim("card")
    assert posted == [HOME + "api/claim"]
    await session.close()


@pytest.mark.parametrize("status", [200, 409, 503])
async def test_only_explicit_rejections_are_retryable(status):
    def respond(req):
        return httpx.Response(status, json={"ok": False, "reason": "not_done"})

    session = await Portal(httpx.MockTransport(respond)).session(Account("DEMO01"))
    session.board = html()
    if status < 500:
        result = await session.claim("card")
        assert result == {"ok": False, "reason": "官网暂未查到任务完成记录"}
    else:
        with pytest.raises(PortalError):
            await session.claim("card")
    await session.close()
