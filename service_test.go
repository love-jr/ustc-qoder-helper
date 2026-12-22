package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The simulated portal lists bounties first and keeps returning the same
// claimable cards. This tests client-side priority and duplicate protection.
type schedulePortal struct {
	steps             []string
	usage, afterClaim string
	initialHTML       string
	openErr           error
	deadline          time.Time
	onClaim           func(string) (ClaimResult, error)
}

func (p *schedulePortal) Open(_, _ string) error { return p.openErr }
func (p *schedulePortal) Close()                 {}
func (p *schedulePortal) Persist() Storage {
	return Storage{Cookies: []StoredCookie{{Name: "sid", Value: "private-test-cookie"}}}
}
func (p *schedulePortal) Deadline() time.Time { return p.deadline }
func (p *schedulePortal) SMSWait() int        { return 0 }
func (p *schedulePortal) SendSMS() error {
	p.steps = append(p.steps, "sms")
	return nil
}
func (p *schedulePortal) Verify(_ string, _ bool) error {
	p.steps = append(p.steps, "verify")
	return nil
}

func (p *schedulePortal) ReadBoard(refresh bool) (*Board, error) {
	if refresh {
		p.steps = append(p.steps, "refresh")
		if p.afterClaim != "" {
			p.usage = p.afterClaim
			p.initialHTML = ""
		}
	} else {
		p.steps = append(p.steps, "read")
	}
	header := p.initialHTML
	if header == "" {
		header = `<div class="px-used">` + p.usage + ` / 1,000<span>85%</span></div>`
	}
	page := header +
		boardCard("findcard", "invite", "已完成") +
		boardCard("wifi", "monthly", "已完成") +
		boardCard("unknown", "other", "已完成") +
		boardCard("meal", "daily", "未完成") +
		boardCard("card", "daily", "已完成") +
		boardCard("checkin", "daily", "今天还没签到")
	return parseBoard(page, time.Now())
}

func (p *schedulePortal) ClaimInitial() (ClaimResult, error) {
	return p.Claim(initialKey)
}

func (p *schedulePortal) EnableRenewal() (*Board, error) {
	return nil, errors.New("unexpected wallet request")
}

func (p *schedulePortal) Claim(id string) (ClaimResult, error) {
	p.steps = append(p.steps, id)
	if p.onClaim != nil {
		return p.onClaim(id)
	}
	return ClaimResult{OK: true, Amount: 100}, nil
}

func (p *schedulePortal) expect(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(p.steps, want) {
		t.Fatalf("portal calls = %v, want %v", p.steps, want)
	}
	p.steps = nil
}

func scheduledService(t *testing.T, dir string, p *schedulePortal) *helper {
	t.Helper()
	v, accounts, err := openVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := newHelper(v, accounts)
	h.open = func(*Account) session { return p }
	return h
}

func serviceCall(t *testing.T, h *helper, c command) view {
	t.Helper()
	v, err := h.execute(c)
	if err != nil {
		t.Fatalf("%s: %v", c.action, err)
	}
	return v
}

func startScheduleTest(t *testing.T, settings Settings) (*helper, string, *schedulePortal) {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY", "")
	p := &schedulePortal{usage: "900"}
	h := scheduledService(t, t.TempDir(), p)
	a := newAccount("DEMO01", settings)
	v := serviceCall(t, h, command{action: "add", id: a.ID, create: a,
		credentials: credentials{Password: "private-test-password", Remember: true}})
	if v.State != "online" || !v.HasPassword || v.Enabled != (v.NextCheck > 0) {
		t.Fatal("unexpected initial session or scheduling state")
	}
	p.expect(t, "read")
	return h, a.ID, p
}

func runDueCheck(h *helper, id string) {
	h.records[id].account.NextCheck = 1
	h.tick()
}

func TestScheduleCategorySwitches(t *testing.T) {
	if s := defaults(); s.AutoMonthly || s.AutoInvite || s.AutoDaily || s.AutoCheckin {
		t.Fatal("automatic claiming must be opt-in")
	}
	for _, tc := range []struct {
		name                            string
		daily, checkin, monthly, invite bool
		want                            []string
	}{
		{"default", false, false, false, false, []string{"read"}},
		{"daily", true, false, false, false, []string{"read", "card", "refresh"}},
		{"checkin requires daily", false, true, false, false, []string{"read"}},
		{"monthly", false, false, true, false, []string{"read", "wifi", "refresh"}},
		{"invite", false, false, false, true, []string{"read", "findcard", "refresh"}},
		{"monthly and invite", false, false, true, true, []string{"read", "wifi", "refresh", "findcard", "refresh"}},
		{"all", true, true, true, true, []string{"read", "checkin", "refresh", "card", "refresh", "wifi", "refresh", "findcard", "refresh"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, id, p := startScheduleTest(t, defaults())
			s := defaults()
			s.AutoDaily, s.AutoCheckin, s.AutoMonthly, s.AutoInvite = tc.daily, tc.checkin, tc.monthly, tc.invite
			serviceCall(t, h, command{action: "settings", id: id, settings: s})
			h = scheduledService(t, h.db.dir, p)
			if h.records[id].account.Settings != s {
				t.Fatal("restart changed claim settings")
			}
			runDueCheck(h, id)
			p.expect(t, tc.want...)
			h.tick()
			p.expect(t) // Not due again yet.
		})
	}
}

func TestInitialGrantBeforeAnyAutoClaim(t *testing.T) {
	s := defaults()
	s.AutoDaily, s.AutoCheckin, s.AutoMonthly, s.AutoInvite = true, true, true, true
	h, id, p := startScheduleTest(t, s)
	p.initialHTML = strings.Replace(fullSeat, "3,000", "2,550", 1) + initialOffer
	runDueCheck(h, id)
	p.expect(t, "read")
	p.initialHTML, p.afterClaim = fullSeat+initialOffer, "600"
	v := serviceCall(t, h, command{action: "sync", id: id})
	p.expect(t, "read", initialKey, "refresh")
	if v.Snapshot.Initial != nil || *v.Snapshot.Quota.Met || !strings.Contains(v.Message, "首次额度成功") {
		t.Fatal("sync lost the initial claim result or ignored the new quota")
	}
	p.usage = "850"
	runDueCheck(h, id)
	p.expect(t, "read", "checkin", "refresh")
}

func TestInitialGrantManualAndOptIn(t *testing.T) {
	for _, paused := range []bool{true, false} {
		s := defaults()
		s.Enabled, s.AutoMonthly = !paused, paused
		h, id, p := startScheduleTest(t, s)
		p.initialHTML, p.afterClaim = fullSeat+initialOffer, "900"
		v := serviceCall(t, h, command{action: "sync", id: id})
		p.expect(t, "read")
		if v.Snapshot.Initial == nil || !v.Snapshot.Initial.CanClaim {
			t.Fatal("manual initial claim not available")
		}
		// A stale task button cannot silently submit either kind of claim.
		task := findTask(v.Snapshot, "wifi")
		serviceCall(t, h, command{action: "claim", id: id, claim: claim{task.ID, task.Period}})
		p.expect(t, "read")
		c := command{action: "claim-initial", id: id}
		serviceCall(t, h, c)
		p.expect(t, "read", initialKey, "refresh")
		serviceCall(t, h, c)
		p.expect(t, "read")
	}
	s := defaults()
	s.AutoMonthly = true
	h, id, p := startScheduleTest(t, s)
	p.initialHTML, p.afterClaim = fullSeat+initialOffer, "900"
	runDueCheck(h, id)
	p.expect(t, "read", initialKey, "refresh", "wifi", "refresh")
}

func TestInitialGrantGuardSurvivesStaleBoardAndRestart(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		s := defaults()
		s.AutoInvite = true
		h, id, p := startScheduleTest(t, s)
		p.initialHTML = fullSeat + initialOffer
		p.onClaim = func(key string) (ClaimResult, error) {
			_, saved, err := openVault(h.db.dir)
			if err != nil || len(saved) != 1 || saved[0].Guards[initialKey].State != "uncertain" || key != initialKey {
				t.Fatal("initial grant must have its own durable guard before submission")
			}
			if unknown {
				return ClaimResult{}, errors.New("timeout")
			}
			return ClaimResult{OK: true, Amount: 2000}, nil
		}
		serviceCall(t, h, command{action: "sync", id: id})
		p.expect(t, "read", initialKey, "refresh")
		h = scheduledService(t, h.db.dir, p)
		runDueCheck(h, id)
		p.expect(t, "read")
		v := serviceCall(t, h, command{action: "claim-initial", id: id})
		p.expect(t, "read")
		if v.Snapshot.Initial.CanClaim || strings.Contains(v.Snapshot.Initial.Reason, "待核实") != unknown {
			t.Fatal("stale form allowed a duplicate or lost the previous outcome")
		}
		// When the site drops the prerequisite it must not affect task claims.
		p.initialHTML, p.onClaim = "", nil
		runDueCheck(h, id)
		p.expect(t, "read", "findcard", "refresh")
	}
}

func TestScheduleBountyInstalments(t *testing.T) {
	s := defaults()
	s.AutoMonthly, s.AutoInvite = true, true
	h, id, p := startScheduleTest(t, s)
	runDueCheck(h, id)
	p.expect(t, "read", "wifi", "refresh", "findcard", "refresh")
	// The monthly card is stale but the next instalment can be claimed on a new check.
	h = scheduledService(t, h.db.dir, p)
	runDueCheck(h, id)
	p.expect(t, "read", "findcard", "refresh")
}

func TestScheduleRechecksUsageAfterEachClaim(t *testing.T) {
	s := defaults()
	s.AutoDaily, s.AutoCheckin, s.AutoMonthly, s.AutoInvite = true, true, true, true
	h, id, p := startScheduleTest(t, s)
	p.afterClaim = "849"
	runDueCheck(h, id)
	p.expect(t, "read", "checkin", "refresh")
	if met := h.records[id].account.assessed().Quota.Met; met == nil || *met {
		t.Fatal("must apply the fresh quota before choosing another task")
	}
	// Once the threshold is met again, an already claimed check-in must not
	// block the remaining daily task, even if the site shows a stale button.
	p.usage = "900"
	runDueCheck(h, id)
	p.expect(t, "read", "card", "refresh")
}

func TestCheckinUnavailableFallsBackToDaily(t *testing.T) {
	settings := defaults()
	settings.AutoDaily, settings.AutoCheckin = true, true
	a := newAccount("DEMO01", settings)
	p := &schedulePortal{usage: "900"}
	b, err := p.ReadBoard(false)
	if err != nil {
		t.Fatal(err)
	}
	a.accept(b)
	checkin := findTask(b, "checkin")
	if checkin == nil {
		t.Fatal("expected check-in on test board")
	}
	checkin.Enabled = false
	if got := a.nextTask(nil); got == nil || got.ID != "card" {
		t.Fatal("a disabled check-in must not block an eligible daily task")
	}
	checkin.Enabled = true
	if got := a.nextTask(map[string]bool{"checkin": true}); got == nil || got.ID != "card" {
		t.Fatal("never retry check-in in the same round")
	}
}

func TestScheduleManualOperations(t *testing.T) {
	s := defaults()
	s.AutoDaily, s.AutoMonthly, s.AutoInvite = true, true, true
	h, id, p := startScheduleTest(t, s)
	v := serviceCall(t, h, command{action: "login", id: id, credentials: credentials{Password: "test-only"}})
	p.expect(t, "read")
	raw, err := json.Marshal(v)
	if err != nil || strings.Contains(string(raw), "private-test-") {
		t.Fatal("public view must not expose credentials or cookies")
	}
	s.Enabled = false
	serviceCall(t, h, command{action: "settings", id: id, settings: s})
	v = serviceCall(t, h, command{action: "sync", id: id})
	p.expect(t, "read")
	if v.NextCheck != 0 {
		t.Fatal("a paused account must remain paused after manual sync")
	}
	runDueCheck(h, id)
	p.expect(t)
	c := command{action: "claim", id: id, claim: claim{Task: "wifi", Period: "2000-01"}}
	serviceCall(t, h, c)
	p.expect(t, "read")
	c.Period = periodFor("monthly", time.Now())
	p.usage = "849.99"
	serviceCall(t, h, c)
	p.expect(t, "read")
	p.usage = "850"
	serviceCall(t, h, c)
	p.expect(t, "read", "wifi", "refresh")
	v = serviceCall(t, h, c)
	p.expect(t, "read")
	if !findTask(v.Snapshot, "wifi").Claimed || v.NextCheck != 0 {
		t.Fatal("manual claim should remain confirmed while scheduling is paused")
	}
}

func TestSyncRunsRulesOnceBeforeDueTime(t *testing.T) {
	s := defaults()
	s.AutoDaily, s.AutoCheckin = true, true
	h, id, p := startScheduleTest(t, s)
	next := time.Now().Add(4 * time.Minute).Unix()
	h.records[id].account.NextCheck = next
	p.afterClaim = "849"
	v := serviceCall(t, h, command{action: "sync", id: id})
	p.expect(t, "read", "checkin", "refresh")
	if v.NextCheck != next || !findTask(v.Snapshot, "checkin").Claimed || findTask(v.Snapshot, "card").Claimed {
		t.Fatal("sync must check in immediately, re-evaluate usage and preserve the timer")
	}
	h.tick()
	p.expect(t)
	p.usage = "900"
	v = serviceCall(t, h, command{action: "sync", id: id})
	p.expect(t, "read", "card", "refresh")
	if v.NextCheck != next {
		t.Fatal("a second sync postponed the timer")
	}
}

func TestSyncAtDueTimeConsumesPendingCheck(t *testing.T) {
	s := defaults()
	s.AutoInvite = true
	s.Interval = 1
	h, id, p := startScheduleTest(t, s)
	h.records[id].account.NextCheck = time.Now().Unix() - 1
	before := time.Now().Unix()
	v := serviceCall(t, h, command{action: "sync", id: id})
	h.tick()
	p.expect(t, "read", "findcard", "refresh")
	if v.NextCheck < before+60 || v.NextCheck > time.Now().Unix()+60 {
		t.Fatal("one-minute interval should start after the current round")
	}
}

func TestSyncRespectsQuotaAndInactiveCategories(t *testing.T) {
	s := defaults()
	s.AutoMonthly = true
	h, id, p := startScheduleTest(t, s)
	p.usage = "849"
	v := serviceCall(t, h, command{action: "sync", id: id})
	p.expect(t, "read")
	if !strings.Contains(v.Message, "没有符合自动领取条件") {
		t.Fatal("immediate check should report that nothing qualified")
	}
	p.usage = "850"
	serviceCall(t, h, command{action: "sync", id: id})
	p.expect(t, "read", "wifi", "refresh")
	serviceCall(t, h, command{action: "sync", id: id})
	p.expect(t, "read")
}

func TestScheduleUncertainClaimsSurviveRestart(t *testing.T) {
	s := defaults()
	s.AutoInvite = true
	h, id, p := startScheduleTest(t, s)
	p.onClaim = func(task string) (ClaimResult, error) {
		// Simulate a crash at the exact point the server receives the request.
		_, accounts, err := openVault(h.db.dir)
		if err != nil || len(accounts) != 1 || accounts[0].Guards[task].State != "uncertain" {
			t.Error("claim intent was not durable at POST time")
		}
		return ClaimResult{}, errors.New("private-test-timeout")
	}
	runDueCheck(h, id)
	p.expect(t, "read", "findcard", "refresh")
	h = scheduledService(t, h.db.dir, p)
	task := findTask(h.records[id].account.assessed(), "findcard")
	if task == nil || !task.Guarded || task.CanClaim || task.Claimed {
		t.Fatal("unknown claim must remain blocked until the period changes")
	}
	runDueCheck(h, id)
	p.expect(t, "read")
	serviceCall(t, h, command{action: "claim", id: id, claim: claim{Task: task.ID, Period: task.Period}})
	p.expect(t, "read")
}

func TestScheduleExplicitRefusalCanRetry(t *testing.T) {
	s := defaults()
	s.AutoMonthly, s.AutoInvite = true, true
	h, id, p := startScheduleTest(t, s)
	p.onClaim = func(string) (ClaimResult, error) {
		return ClaimResult{Reason: "官网暂未查到任务完成记录"}, nil
	}
	runDueCheck(h, id)
	p.expect(t, "read", "wifi", "refresh")
	if len(h.records[id].account.Guards) != 0 {
		t.Fatal("explicit refusal left a duplicate guard")
	}
	p.onClaim = nil
	runDueCheck(h, id)
	p.expect(t, "read", "wifi", "refresh", "findcard", "refresh")
}

func TestScheduleVerificationPausesAndExpires(t *testing.T) {
	s := defaults()
	s.AutoMonthly = true
	h, id, p := startScheduleTest(t, s)
	p.openErr = errVerification
	p.deadline = time.Now().Add(time.Minute)
	runDueCheck(h, id)
	h.tick()
	p.expect(t)
	if a := h.records[id].account; a.State != "otp" || a.NextCheck != 0 {
		t.Fatal("verification must pause scheduling without sending SMS")
	}
	serviceCall(t, h, command{action: "sms", id: id})
	v := serviceCall(t, h, command{action: "verify", id: id, verification: verification{Pin: "123456"}})
	p.expect(t, "sms", "verify", "read")
	if v.State != "online" || v.NextCheck == 0 {
		t.Fatal("successful verification must restore scheduled checks")
	}
	runDueCheck(h, id)
	p.deadline = time.Now().Add(-time.Minute)
	h.tick()
	p.expect(t)
	if r := h.records[id]; r.account.State != "login" || r.pending != nil || r.account.NextCheck != 0 {
		t.Fatal("expired verification session still active")
	}
}

func TestScheduleAccountExclusion(t *testing.T) {
	h, id, p := startScheduleTest(t, defaults())
	h.records[id].account.NextCheck = 1
	r, err := h.acquire(command{action: "sync", id: id})
	if err != nil || r == nil || !r.busy {
		t.Fatal("failed to reserve account")
	}
	for _, action := range []string{"sync", "delete", "claim", "settings"} {
		if _, err := h.execute(command{action: action, id: id}); err == nil {
			t.Errorf("%s was allowed while account was busy", action)
		}
	}
	h.tick()
	p.expect(t)
	other := newAccount("DEMO02", defaults())
	serviceCall(t, h, command{action: "add", id: other.ID, create: other})
	p.expect(t, "read")
	serviceCall(t, h, command{action: "delete", id: other.ID})
	h = scheduledService(t, h.db.dir, p)
	if len(h.records) != 1 || h.records[id] == nil {
		t.Fatal("a busy account must not interfere with other accounts")
	}
}
