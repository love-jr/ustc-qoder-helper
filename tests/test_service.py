import asyncio
import time

import pytest

from helper.board import period_for
from helper.browser import LoginRequired, VerificationRequired
from helper.service import ActionError, Helper
from helper.store import Account, Store


class FakePortal:
    def __init__(self, snapshot):
        self.data = snapshot()
        self.claims = []
        self.result = {"ok": True, "amount": 1000}
        self.login = None
        self.refreshed = None

    async def session(self, account):
        return self

    async def open(self, account, password):
        if self.login:
            raise self.login()

    async def persist(self, account):
        account.storage = {"cookies": [{"value": "sensitive-cookie"}]}

    async def read_board(self, refresh=False):
        return self.refreshed if refresh and self.refreshed else self.data

    async def claim(self, task):
        self.claims.append(task)
        if self.result is None:
            raise TimeoutError()
        return self.result

    async def close(self):
        pass


@pytest.fixture
async def context(tmp_path, snapshot):
    portal = FakePortal(snapshot)
    db = Store(tmp_path)
    a = Account("TEST1", auto_daily=True, state="online", next_check=1)
    db.save(a)
    helper = Helper(db, portal)
    yield helper, portal, a
    await helper.close()
    db.close()


async def test_first_login_and_manual_sync_never_auto_claim(context):
    helper, p, a = context
    await helper.sync(a.id)
    await helper.add("TEST2", "secret", True, {"auto_daily": True})
    assert not p.claims


async def test_auto_only_daily_completed_and_recheck_after_success(context, snapshot):
    helper, p, a = context
    await helper.tick()
    assert p.claims == ["card"]
    assert a.guards["card"]["state"] == "confirmed"
    a.auto_checkin = True
    a.next_check = 1
    await helper.tick()
    assert p.claims == ["card", "checkin"]
    assert all("sensitive" not in str(v) for v in helper.view(a).values())


async def test_stop_on_quota_drop(context, snapshot):
    helper, p, a = context
    p.refreshed = snapshot("900 / 2000")
    a.auto_checkin = True
    await helper.tick()
    assert p.claims == ["card"]
    assert not helper.view(a)["snapshot"]["quota"]["met"]


async def test_manual_monthly_fresh_read_and_period(context, snapshot):
    helper, p, a = context
    period = period_for("monthly")
    p.data = snapshot("849 / 1000")
    await helper.sync(a.id, claim=("wifi", period))
    assert not p.claims
    p.data = snapshot()
    await helper.sync(a.id, claim=("wifi", "old-period"))
    assert not p.claims
    await helper.sync(a.id, claim=("wifi", period))
    await helper.sync(a.id, claim=("wifi", period))
    assert p.claims == ["wifi"]


async def test_lost_response_prevents_retry_after_restart(context, tmp_path):
    helper, p, a = context
    p.result = None
    await helper.tick()
    assert p.claims == ["card"]
    db2 = Store(tmp_path)
    try:
        h2 = Helper(db2, p)
        assert h2.view(db2.accounts[a.id])["snapshot"]["tasks"][0]["guarded"]
        await h2.sync(a.id, claim=("card", period_for("daily")))
        assert p.claims == ["card"]
    finally:
        db2.close()


async def test_refusal_does_not_count_as_success(context):
    helper, p, a = context
    p.result = {"ok": False, "reason": "核验失败"}
    await helper.tick()
    assert not a.guards and "核验失败" in a.message
    assert p.claims == ["card"]


async def test_exclusivity_and_pausing(context):
    helper, p, a = context
    async with helper.exclusive(a.id):
        with pytest.raises(ActionError):
            await helper.sync(a.id)
        with pytest.raises(ActionError):
            await helper.delete(a.id)
        await helper.tick()
    a.enabled = False
    await helper.tick()
    assert not p.claims


async def test_mfa_pauses_scheduler_and_expires(context):
    helper, p, a = context
    p.login = VerificationRequired
    p.deadline = time.monotonic() + 300
    p.sent_at = 0
    await helper.tick()
    assert a.state == "otp" and a.next_check == 0
    p.deadline = 0
    await helper.tick()
    assert a.state == "login" and a.id not in helper.pending
    p.login = LoginRequired
    await helper.sync(a.id)
    assert a.next_check == 0
    assert not p.claims


async def test_concurrent_different_accounts(context):
    helper, _p, a = context
    x, y = await asyncio.gather(
        helper.add("TEST2", "first", True, {}), helper.add("TEST3", "second", False, {})
    )
    assert x["has_password"] and not y["has_password"] and x["id"] != y["id"]
    await helper.delete(x["id"])
    assert set(helper.store.accounts) == {a.id, y["id"]}
