from datetime import UTC, datetime

import pytest
from conftest import card, html

from helper.board import BoardError, assess, parse_board, period_for


@pytest.mark.parametrize(
    ("used", "met", "gap"),
    [
        ("849", False, 1),
        ("849.99", False, 1),
        ("850", True, 0),
        ("982", True, 0),
    ],
)
def test_raw_values_override_rendered_85(used, met, gap):
    result = assess(parse_board(html(f"{used} / 1,000")), 85, {})
    assert result["quota"]["met"] is met
    assert result["quota"]["gap"] == gap
    assert result["tasks"][0]["can_claim"] is met


def test_threshold_from_site_and_stricter_local_setting():
    s = parse_board(html("802 / 1,000", 80))
    assert assess(s, 85, {})["tasks"][0]["can_claim"]
    assert not assess(s, 85, {}, follow_site=False)["tasks"][0]["can_claim"]
    s = parse_board(html("900 / 1000", 92.5))
    assert not assess(s, 50, {}, follow_site=False)["tasks"][0]["can_claim"]


def test_rounded_boundary_and_missing_values():
    for quota in (
        "<div class=px-used>85%</div>",
        "<div class=px-used>85.0%</div>",
        "<div class=px-used>0 / 0 85%</div>",
        "<div id=px-pool>已用 98 / 100</div>",
    ):
        r = assess(parse_board(quota + card()), 85, {})
        assert r["quota"]["met"] is None
        assert not r["tasks"][0]["can_claim"]
    assert assess(parse_board("<div class=px-used>86%</div>" + card()), 85, {})["quota"]["met"]


def test_non_pixel_stats_reconstruct_total():
    page = """
    <div class=stat><div class=k>席位额度</div><div class=v>3,000<small>/ 3,000</small></div></div>
    <div class=stat><div class=k>已领共享额度</div><div class=s>已用 5,490 / 7,000 · 上限 30,000</div></div>
    <div class=stat><div class=k>总额度已用</div><div class=v>85%</div><div class=s>领取门槛 85%</div></div>
    """
    q = assess(parse_board(page + card()), 85, {})["quota"]
    assert (q["total"], q["rate"], q["gap"], q["met"]) == ("10000", "84.9", 10, False)


def test_task_status_is_independent_of_eligibility(snapshot):
    tasks = assess(snapshot(disabled=True), 85, {})["tasks"]
    assert [t["category"] for t in tasks[:5]] == ["daily", "daily", "monthly", "invite", "other"]
    assert tasks[0]["done"] and not tasks[0]["can_claim"]
    assert not tasks[1]["done"] and tasks[1]["can_claim"]  # explicit sign-in action
    assert not tasks[5]["done"] and not tasks[5]["can_claim"]
    assert tasks[-1]["claimed"] and not tasks[-1]["can_claim"]
    assert tasks[0]["title"] == "示例card" and tasks[0]["amount"] == "+1,000"
    assert "form-token" not in str(tasks)


def test_ambiguous_or_missing_tasks_fail_closed():
    with pytest.raises(BoardError):
        parse_board("<a href='/qoder/auth/login'>登录</a>")
    with pytest.raises(BoardError):
        parse_board(html(cards=card() + card()))
    for c in [card(token=""), card(status="未知"), card(disabled=True)]:
        assert not assess(parse_board(html(cards=c)), 85, {})["tasks"][0]["can_claim"]


def test_beijing_midnight_change_invalidates_old_snapshot():
    before = datetime(2026, 1, 31, 15, 59, tzinfo=UTC)
    after = datetime(2026, 1, 31, 16, 0, tzinfo=UTC)
    assert period_for("daily", before) == "2026-01-31"
    assert period_for("monthly", after) == "2026-02"
    assert not assess(parse_board(html(), before), 85, {}, when=after)["tasks"][0]["can_claim"]
