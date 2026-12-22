package main

import (
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"
)

var errVerification = errors.New("需要短信验证，定时检查已暂停")

type loginError string

func (e loginError) Error() string { return string(e) }
func needLogin(msg string) error   { return loginError(msg) }

type userError string

func (e userError) Error() string  { return string(e) }
func portalError(msg string) error { return userError(msg) }

type ClaimResult struct {
	OK      bool
	Amount  int64
	Outcome string // A queued reward or a successful check-in without a reward.
	Reason  string // An explicit refusal, safe to display.
}
type session interface {
	Open(username, password string) error
	Persist() Storage
	SendSMS() error
	Verify(pin string, trust bool) error
	ReadBoard(refresh bool) (*Board, error)
	EnableRenewal() (*Board, error)
	ClaimInitial() (ClaimResult, error)
	Claim(id string) (ClaimResult, error)
	Close()
	Deadline() time.Time
	SMSWait() int
}

func (a *Account) pause(msg string) {
	a.State = "login"
	a.Message = msg
	a.NextCheck = 0
	a.log("warn", msg)
}

func (a *Account) canSchedule() bool {
	return a.Enabled && (a.State == "online" || a.State == "error")
}

func (a *Account) schedule(keepEarlier bool) {
	if !a.canSchedule() {
		a.NextCheck = 0
		return
	}
	delay := a.Interval * 60
	if a.Failures > 0 {
		delay = max(delay, 300<<min(a.Failures, 6))
	}
	now := time.Now().Unix()
	next := now + int64(delay)
	// A successful extra check must not postpone a future timer. If it
	// overlapped an already due check, count it as that round instead.
	if keepEarlier && a.State == "online" && a.NextCheck > now {
		next = min(next, a.NextCheck)
	}
	a.NextCheck = next
}
func (a *Account) accept(snapshot *Board) {
	now := time.Now()
	a.State = "online"
	a.Snapshot = snapshot
	a.Message = "已同步最新任务"
	a.CheckedAt = now.Unix()
	a.Failures = 0
	for id, g := range a.Guards {
		// The initial grant is independent of daily and monthly task resets.
		if id != initialKey && g.Period != periodFor(g.Category, now) {
			delete(a.Guards, id)
		}
	}
}
func (a *Account) assessed() *Board {
	return assess(a.Snapshot, a.Threshold, a.Guards, a.FollowSite, time.Now())
}
func (a *Account) hasAutoClaims() bool {
	return a.Enabled && (a.AutoDaily || a.AutoMonthly || a.AutoInvite)
}
func (a *Account) allows(t Task) bool {
	if !a.Enabled {
		return false
	}
	switch t.Category {
	case "daily":
		return a.AutoDaily && (t.ID != "checkin" || a.AutoCheckin)
	case "monthly":
		return a.AutoMonthly
	case "invite":
		return a.AutoInvite
	}
	return false
}

// Select one task per fresh snapshot. The site's display order can change.
func (a *Account) nextTask(attempted map[string]bool) *Task {
	b := a.assessed()
	if b == nil {
		return nil
	}
	eligible := func(t Task) bool {
		return t.CanClaim && !attempted[t.ID] && a.allows(t)
	}
	// A single reward can bring usage below the threshold. Give an eligible
	// daily check-in the first slot even when the site lists it last.
	if t := findTask(b, "checkin"); t != nil && t.Category == "daily" && eligible(*t) {
		return t
	}
	for _, category := range []string{"daily", "monthly", "invite"} {
		for i, t := range b.Tasks {
			if t.Category == category && eligible(t) {
				return &b.Tasks[i]
			}
		}
	}
	return nil
}

// Records expose the last finished operation to readers during network requests.
// Only the current writer may touch the pending HTTP session.
type record struct {
	account *Account
	pending session
	busy    bool
}
type helper struct {
	mu      sync.Mutex
	records map[string]*record
	db      *vault
	slots   chan struct{}
	open    func(*Account) session
}

func newHelper(db *vault, accounts []*Account) *helper {
	h := &helper{records: make(map[string]*record), db: db, slots: make(chan struct{}, 3), open: newSession}
	for _, a := range accounts {
		h.records[a.ID] = &record{account: a}
	}
	return h
}

type view struct {
	Profile
	HasPassword bool   `json:"has_password"`
	Busy        bool   `json:"busy"`
	Snapshot    *Board `json:"snapshot"`
	ExpiresIn   int    `json:"expires_in"`
	SMSWait     int    `json:"sms_wait"`
}

func (r *record) view() view {
	a := r.account
	v := view{Profile: a.Profile, HasPassword: a.Password != "", Busy: r.busy, Snapshot: a.assessed()}
	if !r.busy && r.pending != nil {
		v.ExpiresIn = max(0, int(time.Until(r.pending.Deadline()).Seconds()))
		v.SMSWait = r.pending.SMSWait()
	}
	return v
}

type command struct {
	action, id string
	create     *Account
	settings   Settings
	credentials
	verification
	claim
}
type credentials struct {
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}
type verification struct {
	Pin   string `json:"pin"`
	Trust bool   `json:"trust"`
}
type claim struct {
	Task   string `json:"task"`
	Period string `json:"period"`
}

var errMissing = errors.New("账号不存在")

func (h *helper) acquire(c command) (*record, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a := c.create; a != nil {
		for _, r := range h.records {
			if r.account.Username == a.Username {
				return nil, portalError("该账号已经存在，请直接切换账号")
			}
		}
		h.records[a.ID] = &record{account: a}
	}
	r := h.records[c.id]
	if r == nil {
		return nil, errMissing
	}
	if r.busy {
		return nil, portalError("该账号正在执行操作，请稍后重试")
	}
	if (c.action == "claim" || c.action == "claim-initial") && r.account.State != "online" {
		return nil, portalError("请先成功同步账号")
	}
	if (c.action == "sms" || c.action == "verify") && r.pending == nil {
		return nil, portalError("没有待验证的登录，请重新同步")
	}
	if c.action == "auto" && !r.due() {
		return nil, nil
	}
	if c.action == "expire" && (r.pending == nil || time.Now().Before(r.pending.Deadline())) {
		return nil, nil
	}
	r.busy = true
	return r, nil
}
func (r *record) due() bool {
	a := r.account
	return a.canSchedule() && a.NextCheck != 0 && a.NextCheck <= time.Now().Unix()
}

func (h *helper) execute(c command) (view, error) {
	r, err := h.acquire(c)
	if r == nil {
		return view{}, err
	}
	a := *r.account
	a.Guards = maps.Clone(a.Guards)
	pending := r.pending
	if c.action == "delete" {
		err = h.db.remove(c.id)
	} else {
		switch c.action {
		case "settings":
			a.Settings = c.settings
			a.log("info", "已更新账号与领取设置")
		case "forget":
			a.Password = ""
			a.log("info", "已移除保存的统一认证密码")
		case "expire":
			pending.Close()
			pending = nil
			a.pause("验证已过期，请重新登录")
		default:
			h.slots <- struct{}{}
			pending, err = h.run(&a, c, pending)
			<-h.slots
		}
		if c.action != "sms" && c.action != "forget" {
			a.schedule(c.action == "sync")
		}
		if err == nil {
			err = h.db.save(&a)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	r.busy = false
	if err != nil {
		// A claim may already have reached the site. Never lose its guard or
		// silently resume scheduled work when we cannot save the result.
		if pending != nil {
			pending.Close()
		}
		r.pending = nil
		if c.create != nil {
			delete(h.records, c.id)
		} else {
			r.account.Guards = a.Guards
			r.account.pause("保存账号失败，请检查数据目录后重新同步")
		}
		return view{}, err
	}
	if c.action == "delete" {
		if pending != nil {
			pending.Close()
		}
		delete(h.records, c.id)
		return view{}, nil
	}
	r.account = &a
	r.pending = pending
	return r.view(), nil
}

func (h *helper) run(a *Account, c command, s session) (session, error) {
	var err error
	switch c.action {
	case "sms", "verify":
		if c.action == "sms" {
			err = s.SendSMS()
			if err == nil {
				a.Message = "已请求短信验证码，请在有效期内输入"
				return s, nil
			}
		} else {
			err = s.Verify(c.Pin, c.Trust)
		}
		if msg, ok := err.(userError); ok {
			a.Message = msg.Error()
			return s, nil
		}
		if err != nil {
			s.Close()
			a.pause("本次验证已中断，请重新同步")
			if msg, ok := err.(loginError); ok {
				a.Message = msg.Error()
			}
			return nil, nil
		}
	default:
		if s != nil {
			s.Close()
		}
		password := a.Password
		if c.action == "add" || c.action == "login" {
			password = c.Password
			a.Password = ""
			if c.Remember {
				a.Password = password
			}
		}
		s = h.open(a)
		err = s.Open(a.Username, password)
		if errors.Is(err, errVerification) {
			a.State = "otp"
			a.Message = err.Error()
			a.log("warn", a.Message)
			return s, nil
		}
	}
	defer s.Close()
	if err == nil {
		a.Storage = s.Persist()
		var b *Board
		b, err = s.ReadBoard(false)
		// Renewal is an account preference, independent of task automation.
		// Only attempt it once per sync, never on each post-claim refresh.
		if err == nil && b.Wallet != nil && b.Wallet.AutoRenew != nil && !*b.Wallet.AutoRenew {
			b, err = s.EnableRenewal()
			a.Storage = s.Persist()
			if err == nil && b.Wallet != nil && b.Wallet.AutoRenew != nil && *b.Wallet.AutoRenew {
				a.log("ok", "已开启官网自动续领")
			} else {
				a.log("warn", "未能确认官网自动续领已开启，下次同步时再检查")
			}
		}
		if err == nil {
			a.accept(b)
		}
	}
	if err != nil {
		if msg, ok := err.(loginError); ok {
			a.pause(msg.Error())
			return nil, nil
		}
		a.Failures++
		a.State = "error"
		a.Message = "同步失败，请检查网络及官网状态"
		if msg, ok := err.(userError); ok {
			a.Message = msg.Error()
		}
		a.log("warn", a.Message)
		return nil, nil
	}
	switch c.action {
	case "claim-initial":
		_, err = h.issueInitial(a, s, false)
	case "claim":
		_, err = h.issue(a, s, c.claim, false)
	case "auto", "sync":
		if !a.hasAutoClaims() {
			break
		}
		// Reuse the board just fetched. Both triggers share eligibility,
		// account locking, claim guards, and the per-round attempt limit.
		tried := make(map[string]bool)
		if a.Snapshot.Initial != nil {
			var more bool
			more, err = h.issueInitial(a, s, true)
			if err != nil || !more || a.Snapshot.Initial != nil {
				break
			}
			tried[initialKey] = true
		}
		for {
			t := a.nextTask(tried)
			if t == nil {
				break
			}
			tried[t.ID] = true
			var more bool
			more, err = h.issue(a, s, claim{t.ID, t.Period}, true)
			if err != nil || !more {
				break
			}
		}
		if c.action == "sync" && len(tried) == 0 {
			a.Message = "已同步，当前没有符合自动领取条件的任务"
		}
	}
	a.Storage = s.Persist()
	return nil, err
}

func findTask(b *Board, id string) *Task {
	if b != nil {
		for i, t := range b.Tasks {
			if t.ID == id {
				return &b.Tasks[i]
			}
		}
	}
	return nil
}

func (h *helper) issueInitial(a *Account, s session, auto bool) (bool, error) {
	initial := a.assessed().Initial
	if initial == nil {
		a.Message = "官网当前无需领取首次额度"
		return false, nil
	}
	if !initial.CanClaim {
		a.Message = initial.Reason
		return false, nil
	}
	return h.submit(a, s, initialKey, "首次额度", Guard{Period: "once", Category: "initial"}, auto)
}

func (h *helper) issue(a *Account, s session, c claim, auto bool) (bool, error) {
	t := findTask(a.assessed(), c.Task)
	if t == nil || t.Period != c.Period || !t.CanClaim || (auto && !a.allows(*t)) {
		reason := "任务或周期已变更"
		if t != nil && t.Period == c.Period && t.Reason != "" {
			reason = t.Reason
		}
		a.Message = "未提交领取 · " + reason
		a.log("warn", a.Message)
		return false, nil
	}
	return h.submit(a, s, t.ID, t.Title, Guard{Period: t.Period, Category: t.Category}, auto)
}

func (h *helper) submit(a *Account, s session, id, title string, g Guard, auto bool) (bool, error) {
	action := "手动领取 · " + title
	if auto {
		action = "自动领取 · " + title
	}
	g.State = "uncertain"
	a.Guards[id] = g
	a.log("info", action+"，正在核对结果")
	if err := h.db.save(a); err != nil {
		return false, err
	}
	var result ClaimResult
	var postErr error
	if id == initialKey {
		result, postErr = s.ClaimInitial()
	} else {
		result, postErr = s.Claim(id)
	}
	if postErr == nil && result.OK {
		g.State = "confirmed"
		a.Guards[id] = g
		if err := h.db.save(a); err != nil {
			return false, err
		}
	}
	updated, readErr := s.ReadBoard(true)
	var fresh *Task
	if readErr == nil {
		a.accept(updated)
		fresh = findTask(updated, id)
	} else {
		a.State = "error"
		a.Failures++
	}
	if postErr == nil && !result.OK && result.Reason != "" {
		delete(a.Guards, id)
		a.Message = action + "未发放，" + result.Reason
		a.log("warn", a.Message)
		return false, nil
	}
	if postErr == nil && result.OK || fresh != nil && fresh.Claimed && fresh.Period == g.Period {
		g.State = "confirmed"
		a.Guards[id] = g
		// Some bounty tasks pay in instalments. A new check may redeem the next one.
		if g.Category == "invite" && fresh != nil && !fresh.Claimed {
			delete(a.Guards, id)
		}
		a.Message = action + "成功"
		switch result.Outcome {
		case "saved":
			if result.Amount > 0 {
				a.Message += fmt.Sprintf("，%d 积分待发放", result.Amount)
			} else {
				a.Message += "，积分待发放"
			}
		case "sold_out":
			a.Message += "，今日名额已用完，未获积分"
		default:
			if result.Amount > 0 {
				a.Message += fmt.Sprintf("（+%d）", result.Amount)
			}
		}
		if readErr != nil {
			a.Message += "，更新额度失败，请稍后同步"
		}
		a.log("ok", a.Message)
		return readErr == nil, nil
	}
	a.Message = action + "结果待核实，已停止重复提交，请在官网确认"
	a.log("warn", a.Message)
	return false, nil
}

func (h *helper) tick() {
	h.mu.Lock()
	var due []command
	for id, r := range h.records {
		if r.busy {
			continue
		}
		if r.pending != nil && !time.Now().Before(r.pending.Deadline()) {
			due = append(due, command{action: "expire", id: id})
		} else if r.due() {
			due = append(due, command{action: "auto", id: id})
		}
	}
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, job := range due {
		wg.Go(func() { _, _ = h.execute(job) })
	}
	wg.Wait()
}
