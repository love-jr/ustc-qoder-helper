package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

var boardTime = time.Date(2026, 1, 31, 15, 59, 0, 0, time.UTC)

const initialOffer = `<div class="card me"><div class="next go">
	<span class="t">可以领取首笔 2,000 credits</span>
	<form data-task=""><input type="hidden" name="csrf" value="initial-token">
	<button type="submit">领取</button></form>
	<span class="d">首次领取无需完成任务。</span></div></div>`

const fullSeat = `<div class="px-used">3,000 / 3,000<span>100.0%</span></div>`

func TestInitialGrantGatesAllTasksIndependently(t *testing.T) {
	cards := boardCard("checkin", "daily", "未签到") + boardCard("wifi", "monthly", "已完成") + boardCard("gift", "invite", "已完成")
	for _, used := range []string{"2,550", "2,999.99", "3,000"} {
		quota := strings.Replace(fullSeat, "3,000", used, 1)
		b := assess(boardFixture(t, quota+initialOffer, cards), 85, nil, true, boardTime)
		if b.Initial == nil || b.Initial.Amount != 2000 || b.Initial.CanClaim != (used == "3,000") || len(b.Tasks) != 3 || !*b.Quota.Met {
			t.Fatalf("unexpected initial grant at %s: %+v", used, b.Initial)
		}
		for _, task := range b.Tasks {
			if task.CanClaim || !strings.Contains(task.Reason, "首次额度") {
				t.Fatalf("unlocked %s at %s", task.ID, used)
			}
		}
		// If the requirement is withdrawn, use the normal threshold, even
		// with the same seat balance and an unrelated mention of first use.
		b = assess(boardFixture(t, quota+`<p>首次使用校园卡</p>`, cards), 85, nil, true, boardTime)
		if b.Initial != nil || !b.Tasks[0].CanClaim {
			t.Fatal("a balance alone must not trigger the first grant")
		}
	}
	locked := strings.Replace(cards, "</h3>", `</h3><span class="why">完成任务后可领；先领上方的首次额度</span>`, 1)
	b := assess(boardFixture(t, fullSeat, locked), 85, nil, true, boardTime)
	if b.Initial == nil || b.Initial.CanClaim || b.Tasks[1].CanClaim {
		t.Fatal("a missing form must not bypass the initial lock")
	}
}

func TestInitialGrantUsesPortalSeatAndAmount(t *testing.T) {
	wait := `<div class="card me"><div class="next wait"><span class="t">用满后可领首笔 2,000 credits</span></div></div>`
	seat := `<div class="stat"><span class="k">席位额度</span><span class="v">3,400 / 4,000</span></div>`
	b := boardFixture(t, seat+wait, "")
	if b.Initial == nil || b.Initial.CanClaim || !strings.Contains(b.Initial.Reason, "用满") {
		t.Fatal("missing prerequisite while waiting for a full seat")
	}
	seat = strings.Replace(seat, "3,400", "4,000", 1)
	b = boardFixture(t, seat+strings.Replace(initialOffer, "2,000 credits", "1,500 Credits", 1), "")
	if b.Initial == nil || !b.Initial.CanClaim || b.Initial.Amount != 1500 {
		t.Fatal("the seat size and first grant must come from the site")
	}
	normal := `<div class="px-used">3,000 / 5,000</div>
	<div class="card me"><div class="next wait"><span class="t">总额度用到 85% 可再领</span></div></div>`
	b = assess(boardFixture(t, normal+seat, ""), 85, nil, true, boardTime)
	if b.Initial != nil || b.Tasks[0].CanClaim || b.Quota.Gap.String() != "1250" {
		t.Fatal("the full seat alone must not override the new total after the grant")
	}
}

func boardCard(id, category, status string) string {
	return fmt.Sprintf(`<div class="task" data-cat="%s">
		<h3>示例%s<span class="amt">+1,000</span></h3>
		<p class="desc">任务描述</p><span class="tag">%s</span>
		<form data-task="%s"><input type="hidden" name="csrf" value="sample-token">
		<button type="submit">领取</button></form><button type="button">详情</button>
		</div>`, category, id, status, id)
}

func boardFixture(t *testing.T, quota, cards string) *Board {
	t.Helper()
	if cards == "" {
		cards = boardCard("card", "daily", "今日已完成")
	}
	b, err := parseBoard(quota+cards, boardTime)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestExactQuotaOverridesDisplayedPercentage(t *testing.T) {
	for _, tc := range []struct {
		used, rate, gap string
		met             bool
	}{
		{"849", "84.9", "1", false},
		{"849.99", "84.999", "1", false},
		{"849.9999999999999999999", "84.999", "1", false},
		{"850", "85", "0", true},
		{"982", "98.2", "0", true},
	} {
		t.Run(tc.used, func(t *testing.T) {
			quota := `<div class="px-used">已用 ` + tc.used + ` / 1,000<span>85%</span></div>`
			b := assess(boardFixture(t, quota, ""), 85, nil, true, boardTime)
			q := b.Quota
			if q.Met == nil || *q.Met != tc.met || q.Gap.String() != tc.gap || q.Rate == nil || *q.Rate != tc.rate || b.Tasks[0].CanClaim != tc.met {
				t.Fatalf("incorrect quota evaluation for %s: %+v", tc.used, q)
			}
		})
	}
}

func TestSiteAndLocalThresholds(t *testing.T) {
	base := `<div class="px-used">802 / 1,000</div><div class="px-meter"><b style="left:80%"></b></div>`
	b := boardFixture(t, base, "")
	if !assess(b, 85, nil, true, boardTime).Tasks[0].CanClaim || assess(b, 85, nil, false, boardTime).Tasks[0].CanClaim {
		t.Fatal("following the site should use the lower site threshold")
	}
	b = boardFixture(t, strings.Replace(base, "80%", "80.21%", 1), "")
	if assess(b, 50, nil, false, boardTime).Tasks[0].CanClaim {
		t.Fatal("a lower local setting cannot override the site")
	}
}

func TestRoundedAndUnknownQuota(t *testing.T) {
	for _, text := range []string{
		"<div class=px-used>85%</div>",
		"<div class=px-used>85.0％</div>",
		"<div class=px-used>0 / 0 85%</div>",
		"<div id=px-pool>已用 98 / 100</div>",
	} {
		b := assess(boardFixture(t, text, ""), 85, nil, true, boardTime)
		if b.Quota.Met != nil || b.Tasks[0].CanClaim {
			t.Errorf("cannot confirm exact eligibility from %s", text)
		}
	}
	for text, want := range map[string]bool{"86%": true, "85.1%": true, "85.01%": true, "84%": false} {
		b := assess(boardFixture(t, "<div class=px-used>"+text+"</div>", ""), 85, nil, true, boardTime)
		if b.Quota.Met == nil || *b.Quota.Met != want {
			t.Errorf("unexpected rounded quota for %s", text)
		}
	}
}

func TestSeatAndSharedQuotaFallback(t *testing.T) {
	page := `<div class=stat><div class=k>席位额度</div><div class=v>3,000<small>/ 3,000</small></div></div>
	<div class=stat><div class=k>已领共享额度</div><div class=s>已用 5,490 / 7,000 · 上限 30,000</div></div>
	<div class=stat><div class=k>总额度已用</div><div class=v>85%</div><div class=s>领取门槛 85%</div></div>`
	q := assess(boardFixture(t, page, ""), 80, nil, true, boardTime).Quota
	if q.Total == nil || *q.Total != "10000" || q.Rate == nil || *q.Rate != "84.9" ||
		q.Threshold != 85 || q.Gap.String() != "10" || q.Met == nil || *q.Met {
		t.Fatalf("incorrect personal quota: %+v", q)
	}
}

func TestQuotaWithThemeBadges(t *testing.T) {
	// Some daily themes omit .px-used and decorate every personal stat.
	page := `<section class="card me"><div class="stats">
	<div class="stat wow-stat-hp"><div class="k"><span class="wow-bar-badge">HP</span>席位额度</div><div class="v">3,000<small>/ 3,000</small></div></div>
	<div class="stat wow-stat-mp"><div class="k">已领共享额度<span class="wow-bar-badge">MP</span></div><div class="v">7,000</div><div class="s">已用 5,490 / 7,000 · 上限 100,000</div></div>
	<div class="stat wow-stat-xp"><div class="k"><span class="wow-bar-badge">XP</span>总额度已用</div><div class="v">85%</div><div class="bar"><span class="mark" style="left:85%"></span></div><div class="s">领取门槛 85%</div></div>
	</div></section><div id="px-pool">已用 99,999 / 100,000</div>`
	for _, tc := range []struct {
		shared, rate, gap string
		met               bool
	}{{"5,490", "84.9", "10", false}, {"5,500", "85", "0", true}} {
		b := assess(boardFixture(t, strings.Replace(page, "5,490", tc.shared, 1), ""), 80, nil, true, boardTime)
		q := b.Quota
		if q.Mode != "exact" || *q.Total != "10000" || *q.Rate != tc.rate || q.Gap.String() != tc.gap ||
			q.Threshold != 85 || q.Met == nil || *q.Met != tc.met || b.Tasks[0].CanClaim != tc.met {
			t.Fatalf("incorrect themed quota for %s: %+v", tc.shared, q)
		}
	}
}

func TestClassicSeatWithoutSharedGrant(t *testing.T) {
	stats := `<div class="stat"><div class="k">席位额度</div><div class="v">3,000<small>/ 3,000</small></div></div>
	<div class="stat"><div class="k">已领共享额度</div><div class="v">0</div><div class="s">本周期还没领过 · 上限 100,000</div></div>`
	for _, badge := range []string{"", `<span class="wow-bar-badge">HP</span>`} {
		html := strings.Replace(stats, "席位额度", badge+"席位额度", 1)
		b := assess(boardFixture(t, initialOffer+html, ""), 85, nil, true, boardTime)
		if b.Quota.Mode != "exact" || *b.Quota.Total != "3000" || !b.Initial.CanClaim || b.Tasks[0].CanClaim {
			t.Fatal("an explicit zero shared balance should preserve the initial seat quota and lock")
		}
	}
	incomplete := strings.Replace(stats, ">0<", ">—<", 1)
	if b := assess(boardFixture(t, incomplete, ""), 85, nil, true, boardTime); b.Quota.Met != nil || b.Tasks[0].CanClaim {
		t.Fatal("an unknown shared balance is not zero")
	}
}

func TestTaskCategoriesStatusesAndEligibility(t *testing.T) {
	cards := strings.Replace(boardCard("card", "daily", "今日已完成"), "<button ", "<button disabled ", 1) +
		boardCard("checkin", "daily", "今天还没签到") +
		`<div class="group">每月任务</div>` + boardCard("wifi", "", "已完成") +
		`<div class="group" data-cat="invite">悬赏</div>` + boardCard("findcard", "", "已完成") +
		boardCard("lab", "new", "未知") + boardCard("meal", "daily", "未完成") +
		`<div class="done">` + boardCard("past", "monthly", "已完成") + `</div>` +
		boardCard("redeemed", "monthly", "本周期已领取")
	b := assess(boardFixture(t, "<div class=px-used>90 / 100</div>", cards), 85, nil, true, boardTime)
	expected := []string{"daily", "daily", "monthly", "invite", "other", "daily", "monthly", "monthly"}
	if len(b.Tasks) != len(expected) {
		t.Fatalf("expected %d tasks, got %d", len(expected), len(b.Tasks))
	}
	for i, task := range b.Tasks {
		if task.Category != expected[i] || task.CanClaim != (i >= 1 && i <= 3) || task.Claimed != (i >= 6) {
			t.Errorf("unexpected task %d: %+v", i, task)
		}
	}
	tasks := b.Tasks
	if !*tasks[0].Done || *tasks[1].Done || tasks[4].Done != nil || *tasks[5].Done {
		t.Error("completion and eligibility are independent")
	}
	if tasks[0].Title != "示例card" || tasks[0].Amount != "+1,000" {
		t.Error("title and amount must be separate")
	}
	raw, err := json.Marshal(b)
	if err != nil || strings.Contains(string(raw), "sample-token") {
		t.Fatal("board must serialize without form tokens")
	}
}

func TestMalformedTasksAreNotClaimable(t *testing.T) {
	card := boardCard("student", "daily", "已完成")
	for _, invalid := range []string{"<a href='/qoder/auth/login'>登录</a>", card + card, boardCard("a ]", "daily", "已完成")} {
		if _, err := parseBoard(invalid, boardTime); err == nil {
			t.Error("expected missing or ambiguous tasks to fail")
		}
	}
	for _, invalid := range []string{
		strings.Replace(card, "sample-token", "", 1),
		strings.Replace(card, "已完成", "未知", 1),
		strings.Replace(card, "<button ", `<button aria-disabled="true" `, 1),
		"<fieldset disabled>" + card + "</fieldset>",
	} {
		b := boardFixture(t, "<div class=px-used>900 / 1000</div>", invalid)
		if assess(b, 85, nil, true, boardTime).Tasks[0].CanClaim {
			t.Error("ineligible task became claimable")
		}
	}
}

func TestPeriodRolloverAndGuardsDoNotMutateSnapshots(t *testing.T) {
	after := boardTime.Add(time.Minute)
	if periodFor("daily", boardTime) != "2026-01-31" || periodFor("monthly", after) != "2026-02" {
		t.Fatal("periods must follow Beijing time")
	}
	legacy := `{"quota":{"used":"850","total":"1000","rate":"85","mode":"exact","site_threshold":null},
		"tasks":[{"id":"wifi","category":"monthly","period":"2026-01","done":true,"enabled":true,"claimed":false}]}`
	var b Board
	if err := json.Unmarshal([]byte(legacy), &b); err != nil {
		t.Fatal(err)
	}
	guard := map[string]Guard{"wifi": {Period: "2026-01", Category: "monthly", State: "uncertain"}}
	if got := assess(&b, 85, guard, true, boardTime).Tasks[0]; !got.Guarded || got.CanClaim {
		t.Fatalf("uncertain claim must be held: %+v", got)
	}
	guard["wifi"] = Guard{Period: "2026-01", Category: "monthly", State: "confirmed"}
	if got := assess(&b, 85, guard, true, boardTime).Tasks[0]; !got.Claimed || got.CanClaim {
		t.Fatalf("confirmed claim must not repeat: %+v", got)
	}
	if assess(&b, 85, nil, true, after).Tasks[0].CanClaim ||
		!assess(&b, 85, nil, true, boardTime).Tasks[0].CanClaim ||
		b.Quota.Met != nil || b.Tasks[0].Claimed || b.Tasks[0].CanClaim || assess(nil, 85, nil, true, after) != nil {
		t.Error("stale periods or raw snapshots not handled correctly")
	}
}
