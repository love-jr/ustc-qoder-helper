"""Parse task cards only. The pool and individual package usage are never user quota."""

import re
from datetime import datetime, timedelta, timezone
from decimal import ROUND_CEILING, ROUND_DOWN, Decimal

from bs4 import BeautifulSoup

CN = timezone(timedelta(hours=8))
NUM = r"(\d[\d,]*(?:\.\d+)?)"
PAIR = re.compile(rf"{NUM}\s*/\s*{NUM}")
PERCENT = re.compile(r"(\d+(?:\.\d+)?)\s*[%％]")


class BoardError(Exception):
    pass


def period_for(category, when=None):
    date = (when or datetime.now(CN)).astimezone(CN)
    return date.strftime("%Y-%m" if category == "monthly" else "%Y-%m-%d")


def _text(node):
    return " ".join(node.stripped_strings) if node else ""


def _pair(node):
    match = PAIR.search(_text(node))
    if match:
        return tuple(Decimal(s.replace(",", "")) for s in match.groups())


def _quota(soup):
    usage = soup.select_one(".px-used")
    pair = _pair(usage)
    marker = soup.select_one(".px-meter b")
    current = _text(usage)
    stats = {}
    for stat in soup.select(".stat"):
        label = _text(stat.select_one(".k"))
        stats[label] = stat
    total_stat = stats.get("总额度已用")
    if total_stat:
        if not current:
            current = _text(total_stat.select_one(".v"))
        if marker is None:
            marker = total_stat.select_one(".mark")
    if not pair and "席位额度" in stats and "已领共享额度" in stats:
        seat = _pair(stats["席位额度"].select_one(".v"))
        shared = _pair(stats["已领共享额度"].select_one(".s"))
        if seat and shared:
            pair = (seat[0] + shared[0], seat[1] + shared[1])

    threshold = None
    left = re.search(r"left\s*:\s*(\d+(?:\.\d+)?)%", marker.get("style", "")) if marker else None
    if not left and total_stat:
        left = PERCENT.search(_text(total_stat.select_one(".s")))
    if left and 0 <= Decimal(left[1]) <= 100:
        threshold = float(left[1])
    rendered = PERCENT.search(current)
    quota = {
        "used": None,
        "total": None,
        "rate": None,
        "mode": "unknown",
        "site_threshold": threshold,
    }
    if pair and pair[1] > 0:
        used, total = pair
        # Display only. Eligibility below uses cross-multiplication before rounding.
        pct = (used * 100 / total).quantize(Decimal("0.001"), rounding=ROUND_DOWN)
        quota.update(
            used=str(used), total=str(total), rate=format(pct.normalize(), "f"), mode="exact"
        )
    elif rendered and not pair:
        quota.update(rate=rendered[1], mode="rounded")
    return quota


def _category(card):
    cat = card.get("data-cat")
    if not cat:
        group = card.find_previous(class_="group")
        if group:
            cat = group.get("data-cat")
            if not cat:
                for word, value in (("每日", "daily"), ("每月", "monthly"), ("悬赏", "invite")):
                    if word in _text(group):
                        return value
    return cat if cat in {"daily", "monthly", "invite"} else "other"


def parse_board(html: str, when=None) -> dict:
    soup = BeautifulSoup(html, "html.parser")
    tasks = {}
    when = when or datetime.now(CN)
    for card in soup.select(".task"):
        form = card.select_one("form[data-task]")
        title = card.select_one("h3")
        if not form or not title:
            continue
        task_id = form.get("data-task", "")
        if not re.fullmatch(r"[a-zA-Z0-9_.-]{1,128}", task_id):
            continue
        if task_id in tasks:
            raise BoardError("发现重复的任务编号，请在官网核对任务")
        reward = card.select_one(".amt")
        amount = _text(reward)
        if reward:
            reward.extract()
        category = _category(card)
        tags = card.select(".tag")
        status = " ".join(map(_text, tags))
        claimed = (
            bool(re.search("已领取|已兑换|已领过|今日已领|本周期已领", status))
            or card.find_parent(class_="done") is not None
        )
        if claimed:
            done = True
        elif any(k in status for k in ["未完成", "还没", "未签到", "未达成"]):
            done = False
        elif card.select_one(".tag.ok") or "已完成" in status:
            done = True
        else:
            done = None
        button = form.select_one("button[type=submit], button:not([type])")
        token = form.select_one("input[name=csrf]")
        enabled = bool(
            button
            and not button.has_attr("disabled")
            and button.get("aria-disabled") != "true"
            and token
            and token.get("value")
        )
        tasks[task_id] = {
            "id": task_id,
            "title": _text(title)[:120],
            "category": category,
            "period": period_for(category, when),
            "description": _text(card.select_one(".desc"))[:260],
            "amount": amount[:32],
            "status": status[:100],
            "why": _text(card.select_one(".why"))[:260],
            "done": done,
            "claimed": claimed,
            "enabled": enabled,
        }
    if not tasks:
        raise BoardError("未读到任务卡片，请在官网检查席位、页面或登录状态")
    return {"quota": _quota(soup), "tasks": list(tasks.values())}


def evaluate_quota(quota, threshold, follow_site=True):
    site = quota.get("site_threshold")
    limit = Decimal(str(threshold))
    if site is not None:
        limit = Decimal(str(site)) if follow_site else max(Decimal(str(site)), limit)
    met, gap = None, None
    reason = "未读取到个人额度，无法确认使用率，已暂停领取"
    if quota["mode"] == "exact":
        diff = Decimal(quota["total"]) * limit - Decimal(quota["used"]) * 100
        met = diff <= 0
        gap = max(0, int((diff / 100).to_integral_value(rounding=ROUND_CEILING)))
        reason = "" if met else f"还需使用 {gap:,} 积分才能达到领取阈值"
    elif quota["mode"] == "rounded":
        shown = Decimal(quota["rate"])
        # The displayed value may have been rounded or truncated by the site.
        unit = Decimal(1).scaleb(shown.as_tuple().exponent)
        if shown - unit >= limit:
            met, reason = True, ""
        elif shown + unit <= limit:
            met, reason = False, "使用率尚未达到领取阈值"
        else:
            reason = "只有官网舍入后的百分比，无法确认是否达标，已暂停领取"
    return {**quota, "met": met, "gap": gap, "reason": reason, "threshold": float(limit)}


def assess(snapshot, threshold, guards, follow_site=True, when=None):
    q = evaluate_quota(snapshot["quota"], threshold, follow_site)
    result = []
    for task in snapshot["tasks"]:
        guard = guards.get(task["id"], {})
        held = guard.get("period") == task["period"]
        confirmed = held and guard["state"] == "confirmed"
        claimed = task["claimed"] or confirmed
        checkin = task["id"] == "checkin" and task["category"] == "daily"
        if claimed:
            reason = "本周期已领取"
        elif held:
            reason = "上次提交结果未确认，请在官网核实"
        elif task["period"] != period_for(task["category"], when):
            reason = "任务周期已变化，请重新同步"
        elif task["done"] is not True and not checkin:
            reason = task["why"] or task["status"] or "无法确认任务完成情况"
        elif q["met"] is not True:
            reason = q["reason"]
        elif not task["enabled"]:
            reason = task["why"] or "官网当前未开放领取"
        else:
            reason = ""
        result.append(
            {
                **task,
                "can_claim": not reason,
                "reason": reason,
                "claimed": claimed,
                "guarded": held and not claimed,
                "done": True if claimed else task["done"],
            }
        )
    return {"quota": q, "tasks": result}
