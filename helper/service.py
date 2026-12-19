"""Account isolation, one-at-a-time claims and scheduling."""

import asyncio
import time
from contextlib import asynccontextmanager

import httpx

from .board import BoardError, assess, period_for
from .cas import LoginRequired, PortalError, VerificationRequired
from .store import Account


class ActionError(Exception):
    def __init__(self, message: str, code: int = 409):
        super().__init__(message)
        self.code = code


def now():
    return int(time.time())


def assessed(account):
    return assess(account.snapshot, account.threshold, account.guards, account.follow_site)


class Helper:
    def __init__(self, store, portal):
        self.store = store
        self.portal = portal
        self.busy = set()
        self.pending = {}
        self.slots = asyncio.Semaphore(3)

    def view(self, account):
        view = account.public()
        view["busy"] = account.id in self.busy
        if account.snapshot:
            view["snapshot"] = assessed(account)
        pending = self.pending.get(account.id)
        if pending:
            view["expires_in"] = max(0, int(pending.deadline - time.monotonic()))
            view["sms_wait"] = (
                max(0, int(pending.sms_interval + 1 + pending.sent_at - time.monotonic()))
                if pending.sent_at
                else 0
            )
        return view

    @asynccontextmanager
    async def exclusive(self, aid: str):
        if aid not in self.store.accounts:
            raise ActionError("账号不存在", 404)
        if aid in self.busy:
            raise ActionError("该账号正在执行操作，请稍后重试")
        self.busy.add(aid)
        try:
            yield self.store.accounts[aid]
        finally:
            self.busy.discard(aid)

    async def discard(self, aid):
        session = self.pending.pop(aid, None)
        if session:
            await session.close()

    async def close(self):
        for aid in list(self.pending):
            await self.discard(aid)
        await self.portal.close()

    async def add(self, username, password, remember, settings):
        if any(a.username == username for a in self.store.accounts.values()):
            raise ActionError("该账号已经存在，请直接切换账号")
        account = Account(username=username, **settings)
        self.store.save(account)
        return await self.sync(account.id, credentials=(password, remember))

    async def delete(self, aid):
        async with self.exclusive(aid) as account:
            await self.discard(aid)
            self.store.delete(account)
        return {"ok": True}

    async def update(self, aid, settings):
        async with self.exclusive(aid) as account:
            for name in (
                "label",
                "threshold",
                "interval",
                "auto_daily",
                "enabled",
                "follow_site",
                "auto_checkin",
            ):
                setattr(account, name, settings[name])
            self.schedule(account)
            account.log("已更新账号与领取设置")
            self.store.save(account)
        return self.view(account)

    async def forget_password(self, aid):
        async with self.exclusive(aid) as account:
            account.password = ""
            account.log("已移除保存的统一认证密码")
            self.store.save(account)
        return self.view(account)

    def schedule(self, account):
        if account.enabled and account.state in ("online", "error"):
            delay = account.interval * 60
            if account.failures:
                delay = max(delay, min(21600, 300 * (2 ** min(account.failures, 6))))
            account.next_check = now() + delay
        else:
            account.next_check = 0

    def pause(self, account, message):
        account.state = "login"
        account.message = message
        account.log(message, "warn")
        account.next_check = 0

    async def send_sms(self, aid):
        async with self.exclusive(aid) as account:
            if aid not in self.pending:
                raise ActionError("没有待验证的登录，请重新同步")
            try:
                await self.pending[aid].send_sms()
                account.message = "已请求短信验证码，请在有效期内输入"
            except LoginRequired as e:
                await self.discard(aid)
                self.pause(account, str(e))
            except PortalError as e:
                raise ActionError(str(e)) from None
            except httpx.HTTPError:
                raise ActionError("短信请求未完成，请稍后重试") from None
            self.store.save(account)
        return self.view(account)

    async def sync(self, aid, *, credentials=None, verification=None, claim=None, automatic=False):
        async with self.exclusive(aid) as account:
            if automatic and (
                not account.enabled or not account.next_check or account.next_check > now()
            ):
                return
            if claim and account.state != "online":
                raise ActionError("请先成功同步账号")
            if verification is not None and aid not in self.pending:
                raise ActionError("验证已过期，请重新同步")
            if verification is None:
                await self.discard(aid)
            password = account.password
            if credentials:
                password, remember = credentials
                account.password = password if remember else ""
                self.store.save(account)
            async with self.slots:
                await self._run(account, password, verification, claim, automatic)
        return self.view(account)

    async def _run(self, account, password, verification, claim, automatic):
        aid = account.id
        session = None
        try:
            if verification:
                session = self.pending.pop(aid)
                try:
                    await session.verify(*verification)
                except PortalError as e:
                    self.pending[aid] = session
                    account.message = str(e)
                    return
            else:
                session = await self.portal.session(account)
                await session.open(account, password)
            await session.persist(account)
            snapshot = await session.read_board()
            self.accept(account, snapshot)
            if claim:
                await self.issue(account, session, *claim, automatic=False)
            elif automatic and account.auto_daily:
                # Each claim can change both the quota and all remaining tasks.
                attempted = set()
                while True:
                    current = assessed(account)
                    ready = next(
                        (
                            t
                            for t in current["tasks"]
                            if t["category"] == "daily"
                            and (t["id"] != "checkin" or account.auto_checkin)
                            and t["can_claim"]
                            and t["id"] not in attempted
                        ),
                        None,
                    )
                    if not ready:
                        break
                    attempted.add(ready["id"])
                    if not await self.issue(
                        account, session, ready["id"], ready["period"], automatic=True
                    ):
                        break
            await session.persist(account)
        except VerificationRequired:
            self.pending[aid] = session
            account.state = "otp"
            account.message = "需要短信验证，定时检查已暂停"
            account.log(account.message, "warn")
        except LoginRequired as e:
            self.pause(account, str(e))
        except (PortalError, BoardError, httpx.HTTPError, OSError, ValueError) as e:
            account.failures += 1
            account.state = "error"
            account.message = (
                str(e)
                if isinstance(e, (PortalError, BoardError))
                else ("访问失败，请检查网络与官网状态")
            )
            account.log(account.message, "warn")
        finally:
            # If verification is interrupted by a network error, never leave a
            # phantom pending challenge which cannot be resumed.
            if account.state == "otp" and aid not in self.pending:
                self.pause(account, "登录验证已中断，请重新登录")
            self.schedule(account)
            self.store.save(account)
            if session and aid not in self.pending:
                await session.close()

    def accept(self, account, snapshot):
        account.snapshot = snapshot
        account.checked_at = now()
        account.state = "online"
        account.message = "已同步最新任务"
        account.failures = 0
        for task_id, guard in list(account.guards.items()):
            if guard["period"] != period_for(guard["category"]):
                account.guards.pop(task_id)

    async def issue(self, account, session, task_id, period, *, automatic):
        current = assessed(account)
        task = next((t for t in current["tasks"] if t["id"] == task_id), None)
        if (
            not task
            or task["period"] != period
            or not task["can_claim"]
            or (
                automatic
                and (
                    task["category"] != "daily"
                    or not account.auto_daily
                    or (task_id == "checkin" and not account.auto_checkin)
                )
            )
        ):
            reason = task["reason"] if task and task["period"] == period else "任务或周期已变更"
            account.message = "未提交领取 · " + reason
            account.log(account.message, "warn")
            return False

        title = task["title"]
        action = ("自动" if automatic else "手动") + "领取 · " + title
        # Record intent before the POST. A crash/timeout must never cause a blind replay.
        guard = {"period": period, "category": task["category"], "state": "uncertain"}
        account.guards[task_id] = guard
        account.log(action + "，正在核对结果")
        self.store.save(account)
        result = None
        try:
            result = await session.claim(task_id)
        except (PortalError, httpx.HTTPError, OSError, ValueError, TypeError):
            account.log("未获得明确的领取答复，正在重新读取任务", "warn")
        if result and result["ok"]:
            guard["state"] = "confirmed"
            self.store.save(account)
        try:
            refreshed = await session.read_board(refresh=True)
            self.accept(account, refreshed)
            updated = next((t for t in refreshed["tasks"] if t["id"] == task_id), None)
        except (PortalError, BoardError, LoginRequired, httpx.HTTPError, OSError, ValueError):
            updated = None
            account.state = "error"
            account.failures += 1
        if result and not result["ok"]:
            account.guards.pop(task_id, None)
            account.message = action + "未发放，" + result["reason"]
            account.log(account.message, "warn")
            return False
        if result or (updated and updated["claimed"] and updated["period"] == period):
            guard["state"] = "confirmed"
            if task["category"] == "invite" and updated and not updated["claimed"]:
                # Invite rewards may allow several instalments. Each requires a fresh user action.
                account.guards.pop(task_id, None)
            amount = result.get("amount") if result else None
            account.message = action + "成功" + (f"（+{amount:,}）" if amount else "")
            if account.state != "online":
                account.message += "，更新额度失败，请稍后同步"
            account.log(account.message, "ok")
            return account.state == "online"
        account.message = action + "结果待核实，本周期已停止重复提交，请在官网确认"
        account.log(account.message, "warn")
        return False

    async def tick(self):
        due = []
        for aid, account in list(self.store.accounts.items()):
            if aid in self.busy:
                continue
            pending = self.pending.get(aid)
            if pending and time.monotonic() >= pending.deadline:
                async with self.exclusive(aid):
                    await self.discard(aid)
                    self.pause(account, "验证已过期，请重新登录")
                    self.store.save(account)
            if (
                account.enabled
                and account.state in ("online", "error")
                and account.next_check
                and account.next_check <= now()
            ):
                due.append(aid)
        await asyncio.gather(
            *(self.sync(aid, automatic=True) for aid in due), return_exceptions=True
        )

    async def worker(self):
        while True:
            await asyncio.sleep(10)
            await self.tick()
