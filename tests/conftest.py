import pytest

from helper.board import parse_board


def card(task_id="card", category="daily", status="今日已完成", disabled=False, token="form-token"):
    ok = "ok" if status in ("已完成", "今日已完成", "本周期已领取") else ""
    return f"""
    <div class='task' data-cat='{category}'><h3>示例{task_id}<span class='amt'>+1,000</span></h3>
    <p class='desc'>测试任务描述</p><div class='trow'><span class='tag {ok}'>{status}</span>
    <form onsubmit='claim(event)' data-task='{task_id}'>
      <input type='hidden' name='csrf' value='{token}'>
      <button type='submit' {"disabled" if disabled else ""}>领取</button>
    </form><button type='button' class='px-open'>详情</button></div></div>"""


def html(usage="900 / 1,000", marker=85, cards=None):
    return f"""<section class="px-balance">
        <div class="px-used">已用 {usage}<span>85%</span></div>
        <div class="px-meter"><i style="width:85%"></i><b style="left:{marker}%"></b></div>
    </section><div id="px-board">{card() if cards is None else cards}</div>"""


@pytest.fixture
def snapshot():
    def make(usage="900 / 1000", disabled=False):
        return parse_board(
            html(
                usage,
                cards=(
                    card(disabled=disabled)
                    + card("checkin", status="今天还没签到")
                    + card("wifi", "monthly")
                    + card("findcard", "invite")
                    + card("lab", "some-new-group")
                    + card("meal", status="未完成")
                    + card("redeemed", "monthly", "本周期已领取", True)
                ),
            )
        )

    return make


@pytest.fixture(autouse=True)
def isolate_secrets(monkeypatch):
    monkeypatch.delenv("ENCRYPTION_KEY", raising=False)
    monkeypatch.delenv("ADMIN_PASSWORD", raising=False)
