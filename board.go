package main

import (
	"cmp"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

// Raw snapshots retain the previous JSON schema. Eligibility is evaluated afresh
// for each request and after every claim, using the current account settings.
type Board struct {
	Quota   Quota         `json:"quota"`
	Wallet  *Wallet       `json:"wallet,omitempty"`
	Initial *InitialGrant `json:"initial,omitempty"`
	Tasks   []Task        `json:"tasks"`
}

// Only present while the portal requires its separate first grant.
type InitialGrant struct {
	Amount   int64  `json:"amount"`
	CanClaim bool   `json:"can_claim"`
	Reason   string `json:"reason"`
}

// Outside the allowed task ID alphabet. This key never goes to the portal.
const initialKey = "@initial"

type Quota struct {
	Used          *string  `json:"used"`
	Total         *string  `json:"total"`
	Rate          *string  `json:"rate"`
	Mode          string   `json:"mode"`
	SiteThreshold *float64 `json:"site_threshold"`
	Threshold     float64  `json:"threshold"`
	Met           *bool    `json:"met"`
	Gap           *big.Int `json:"gap"`
	Reason        string   `json:"reason"`
}

type Task struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Category    string `json:"category"`
	Period      string `json:"period"`
	Description string `json:"description"`
	Amount      string `json:"amount"`
	Status      string `json:"status"`
	Why         string `json:"why"`
	Done        *bool  `json:"done"`
	Claimed     bool   `json:"claimed"`
	Enabled     bool   `json:"enabled"`
	CanClaim    bool   `json:"can_claim"`
	Guarded     bool   `json:"guarded"`
	Reason      string `json:"reason"`
}

var (
	boardZone     = time.FixedZone("Asia/Shanghai", 8*60*60)
	boardID       = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	claimedTag    = regexp.MustCompile("已领取|已兑换|已领过|今日已领|本周期已领")
	incompleteTag = regexp.MustCompile("未完成|还没|未签到|未达成")
	taskState     = regexp.MustCompile(`^(?:今日|今天|本月|本周期)?(?:已完成|未完成|还没签到|未签到|未达成|已领取|已领过|已领|已兑换)$`)
	taskReward    = regexp.MustCompile(`(?i)\+\s*\d[\d,]*(?:\s*(?:credits?|积分))?\s*$`)
	quotaPair     = regexp.MustCompile(`(\d[\d,]*(?:\.\d+)?)\s*[/／]\s*(\d[\d,]*(?:\.\d+)?)`)
	quotaField    = regexp.MustCompile(`席位额度|已领共享额度|总额度已用`)
	quotaLimit    = regexp.MustCompile(`(?:领取门槛|领取阈值)\s*[：:]?\s*(\d+(?:\.\d+)?)\s*[%％]`)
	zeroGrant     = regexp.MustCompile(`^\s*[：:]?\s*0(?:\s|$)`)
	percentText   = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*[%％]`)
	markerLeft    = regexp.MustCompile(`(?:^|;)\s*left\s*:\s*(\d+(?:\.\d+)?)\s*%`)
	initialTitle  = regexp.MustCompile(`(?i)^可(?:以)?领取\s*(?:首笔(?:额度)?|首次额度)\s*([1-9][0-9]{0,8}|[1-9][0-9]{0,2}(?:,[0-9]{3}){1,2})\s*(?:credits?|积分)$`)
	initialLock   = regexp.MustCompile(`先领(?:取)?(?:上方)?(?:的)?(?:首次|首笔)额度`)
	initialWait   = regexp.MustCompile(`(?:首次额度|首笔(?:额度|\s*\d))`)
)

func periodFor(category string, now time.Time) string {
	if category == "monthly" {
		return now.In(boardZone).Format("2006-01")
	}
	return now.In(boardZone).Format(time.DateOnly)
}

// Text() concatenates adjacent nodes and can merge a quota with the next
// percentage, e.g. "849 / 1,000<span>85%</span>".
func boardText(s *goquery.Selection) string {
	var parts []string
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.TextNode {
			if text := strings.TrimSpace(n.Data); text != "" {
				parts = append(parts, text)
			}
		} else if n.Data != "script" && n.Data != "style" && n.Data != "template" && n.Data != "svg" {
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
		}
	}
	for _, node := range s.Nodes {
		visit(node)
	}
	return strings.Join(parts, " ")
}

func boardClip(s string, limit int) string {
	runes := []rune(s)
	return string(runes[:min(len(runes), limit)])
}

func groupCategory(group *goquery.Selection) string {
	if cat := group.AttrOr("data-cat", ""); cat != "" {
		return cat
	}
	label := boardText(group)
	switch {
	case strings.Contains(label, "每日"):
		return "daily"
	case strings.Contains(label, "每月"):
		return "monthly"
	case strings.Contains(label, "悬赏"):
		return "invite"
	}
	return "other"
}

// Use the same form checks when displaying eligibility and just before POST.
// The token stays in the campus session and never enters the snapshot.
func submitToken(form *goquery.Selection) string {
	button := form.Find("button[type=submit], button:not([type])").First()
	_, disabled := button.Attr("disabled")
	if button.Length() == 0 || disabled || strings.EqualFold(button.AttrOr("aria-disabled", ""), "true") ||
		button.ParentsFiltered("fieldset[disabled]").Length() > 0 {
		return ""
	}
	return form.Find("input[name=csrf]").First().AttrOr("value", "")
}

// A theme may wrap the submit form in several layers. Do not borrow a
// heading, status or CSRF token from another form.
func formContainer(form *goquery.Selection, match func(*goquery.Selection) bool) *goquery.Selection {
	for row := form.Parent(); row.Length() != 0 && !row.Is("html, body, main"); row = row.Parent() {
		if row.Find("form[data-task]").Length() != 1 {
			break
		}
		if match(row) {
			return row
		}
		if row.Is(".task, .next, article") {
			break
		}
	}
	return form.Slice(0, 0)
}

// The portal uses an explicitly empty data-task on a dedicated form above
// the task list. Neither the quota size nor a generic empty form implies it.
func readInitial(doc *goquery.Document) (*InitialGrant, string) {
	form := doc.Find(`form[data-task=""]`)
	titles := doc.Find(".t, h2, h3, h4, span, strong, [role=heading]").FilterFunction(func(_ int, el *goquery.Selection) bool {
		return initialTitle.MatchString(boardText(el)) && el.Closest("form, template, [hidden]").Length() == 0
	})
	if titles.Length() == 0 && !initialLock.MatchString(boardText(doc.Find(".why, span, small, [role=status]"))) &&
		!initialWait.MatchString(boardText(doc.Find(".card.me .next.wait .t"))) {
		return nil, ""
	}
	g := &InitialGrant{Reason: "官网尚未开放首次额度"}
	if m := initialTitle.FindStringSubmatch(boardText(titles.First())); m != nil {
		g.Amount, _ = strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 32)
	}
	// Only apply the full-seat rule when the site advertises this step.
	// Use exact balances, not the rounded percentage or the task threshold.
	used, total := readQuotaPair(personalFigures(doc).seat)
	if used == nil {
		used, total = readQuotaPair(boardText(doc.Find(".px-used").First()))
	}
	if used == nil || total.Sign() <= 0 {
		g.Reason = "无法确认席位额度，请在官网核实"
		return g, ""
	}
	if used.Cmp(total) < 0 {
		g.Reason = "用满席位额度后，才能领取首次额度"
		return g, ""
	}
	if form.Length() != 1 || g.Amount <= 0 {
		return g, ""
	}
	panel := formContainer(form, func(row *goquery.Selection) bool {
		return row.HasSelection(titles.First()).Length() == 1
	})
	if panel.Length() == 0 || panel.HasClass("next") && !panel.HasClass("go") {
		return g, ""
	}
	token := submitToken(form)
	if token != "" {
		g.CanClaim, g.Reason = true, ""
	}
	return g, token
}

// Only explicit task state text can replace a missing status badge. Do not
// infer completion from the reward amount or words inside the instructions.
func taskStatus(card *goquery.Selection) string {
	if status := boardText(card.Find(".tag")); status != "" {
		return status
	}
	for _, el := range card.Find("span, small, strong, div, [role=status]").EachIter() {
		if el.ParentsUntilSelection(card).Filter("details, form, button, p, a, h2, h3, h4, h5, h6").Length() == 0 {
			if status := boardText(el); taskState.MatchString(status) {
				return status
			}
		}
	}
	return ""
}

func taskReason(card *goquery.Selection, status string) string {
	if reason := boardText(card.Find(".why").First()); reason != "" {
		return reason
	}
	for _, el := range card.ChildrenFiltered("span, small, [role=note]").EachIter() {
		if text := boardText(el); text != "" && text != status && !taskReward.MatchString(text) {
			return text
		}
	}
	return ""
}

func parseBoard(body string, now time.Time) (*Board, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	if err != nil {
		return nil, errors.New("未能解析任务看板")
	}
	initial, _ := readInitial(doc)
	board := &Board{Quota: parseQuota(doc), Initial: initial, Tasks: []Task{}}
	seen := make(map[string]bool)
	panel := walletPanel(doc)
	if panel.Length() == 1 {
		board.Wallet = readWallet(panel)
		slot := panel.Find(".w-checkin")
		if slot.Length() == 1 && slot.Find("form").Length() == 0 && boardText(slot) == "今日已签到" &&
			doc.Find(`form[data-task="checkin"]`).Length() == 0 {
			board.Tasks = append(board.Tasks, walletCheckin(now, true))
			seen["checkin"] = true
		}
	}
	// The daily check-in can appear both beside the wallet balance and as a
	// task card. The site treats them as one reward, so parse the card and use
	// the wallet entry only as a fallback when no card is present.
	walletSlot := panel.Find(".w-checkin")
	hasCheckinCard := doc.Find(`form[data-task="checkin"]`).FilterFunction(func(_ int, form *goquery.Selection) bool {
		return walletSlot.HasSelection(form).Length() == 0
	}).Length() != 0
	walletCheckinToken := ""
	if hasCheckinCard {
		walletCheckinToken = submitToken(walletSlot.Find(`form[data-task="checkin"]`).First())
	}
	group := "other"
	for _, form := range doc.Find(".group, form[data-task]").EachIter() {
		if form.HasClass("group") {
			group = groupCategory(form)
			continue
		}
		id := form.AttrOr("data-task", "")
		if !boardID.MatchString(id) {
			continue
		}
		if id == "checkin" && hasCheckinCard && walletSlot.HasSelection(form).Length() != 0 {
			continue
		}
		if seen[id] {
			return nil, errors.New("发现重复的任务编号，请在官网核对任务")
		}
		seen[id] = true
		if id == "checkin" && board.Wallet != nil && panel.Find(".w-checkin").HasSelection(form).Length() != 0 {
			t := walletCheckin(now, false)
			t.Enabled = submitToken(form) != ""
			board.Tasks = append(board.Tasks, t)
			continue
		}
		const heading = "h2, h3, h4, h5, h6, [role=heading]"
		card := formContainer(form, func(row *goquery.Selection) bool { return row.Find(heading).Length() != 0 })
		title := card.Find(heading).First()
		if title.Length() == 0 {
			continue
		}
		category := cmp.Or(form.Closest("[data-cat]").AttrOr("data-cat", ""), group)
		switch category {
		case "daily", "monthly", "invite":
		default:
			category = "other"
		}
		reward := boardText(card.Find(".amt").First().Remove())
		name := boardText(title)
		if reward == "" {
			reward = taskReward.FindString(name)
			name = strings.TrimSpace(strings.TrimSuffix(name, reward))
		}
		status := taskStatus(card)
		desc := cmp.Or(boardText(card.Find(".desc").First()), boardText(card.ChildrenFiltered("p").First()))
		claimed := claimedTag.MatchString(status) || card.ParentsFiltered(".done").Length() > 0
		var done *bool
		incomplete := incompleteTag.MatchString(status)
		complete := claimed || !incomplete &&
			(card.Find(".tag.ok").Length() > 0 || strings.Contains(status, "已完成"))
		if complete || incomplete {
			done = &complete
		}
		board.Tasks = append(board.Tasks, Task{
			ID:          id,
			Title:       boardClip(name, 120),
			Category:    category,
			Period:      periodFor(category, now),
			Description: boardClip(desc, 260),
			Amount:      boardClip(reward, 32),
			Status:      boardClip(status, 100),
			Why:         boardClip(taskReason(card, status), 260),
			Done:        done,
			Claimed:     claimed,
			Enabled:     submitToken(form) != "" || id == "checkin" && walletCheckinToken != "",
		})
	}
	if len(board.Tasks) == 0 && initial == nil && board.Wallet == nil {
		return nil, errors.New("未读到任务卡片，请在官网检查席位、页面或登录状态")
	}
	return board, nil
}

func readQuotaPair(text string) (used, total *big.Rat) {
	m := quotaPair.FindStringSubmatch(text)
	if m == nil {
		return nil, nil
	}
	used, _ = new(big.Rat).SetString(strings.ReplaceAll(m[1], ",", ""))
	total, _ = new(big.Rat).SetString(strings.ReplaceAll(m[2], ",", ""))
	if used == nil || total == nil {
		return nil, nil
	}
	return used, total
}

func quotaDecimal(r *big.Rat) *string {
	digits, _ := r.FloatPrec()
	s := r.FloatString(digits)
	return &s
}

type figures struct {
	seat, shared, rate, marker, limit string
	noGrant                           bool
}

// Read only the value that belongs to this label. A threshold percentage
// must never be used as the current usage percentage.
func (f *figures) readField(key, value string, row *goquery.Selection) bool {
	switch key {
	case "席位额度":
		if quotaPair.MatchString(value) {
			f.seat = value
			return true
		}
	case "已领共享额度":
		if quotaPair.MatchString(value) {
			f.shared = value
			return true
		}
		if zeroGrant.MatchString(value) || boardText(row.Find(".v").First()) == "0" {
			f.noGrant = true
			return true
		}
	case "总额度已用":
		if m := quotaLimit.FindStringSubmatchIndex(value); m != nil {
			f.limit = value[m[2]:m[3]]
			value = value[:m[0]]
		}
		if percentText.MatchString(value) || quotaPair.MatchString(value) {
			f.rate = value
		}
		if mark := row.Find(".mark").First().AttrOr("style", ""); mark != "" {
			f.marker = mark
		}
		return f.rate != "" && (f.limit != "" || f.marker != "")
	}
	return false
}

// Locate each personal balance by its meaning. The smallest enclosing row
// with both the label and the value works even when all CSS classes change.
// Never cross into a neighbouring field, the global pool or a task description.
func personalFigures(doc *goquery.Document) figures {
	var f figures
	for _, label := range doc.Find("*").EachIter() {
		node := label.Get(0)
		var key string
		for child := node.FirstChild; child != nil && key == ""; child = child.NextSibling {
			if child.Type == html.TextNode {
				key = quotaField.FindString(child.Data)
			}
		}
		if key == "" || label.Closest("script, style, template, svg, .task, .pkg, #px-pool, [hidden], form, [data-cat]").Length() != 0 {
			continue
		}
		if label.Closest("article, li").Find(`form[data-task]:not([data-task=""])`).Length() != 0 {
			continue
		}
		for row := label; row.Length() != 0 && !row.Is("body, html, main"); row = row.Parent() {
			if row.Find("form[data-task]").Length() != 0 {
				break
			}
			field := row
			if row.Is("dt") && row.Next().Is("dd") {
				field = row.AddSelection(row.Next())
			}
			text := boardText(field)
			if len(quotaField.FindAllString(text, 2)) != 1 || strings.Contains(text, "共享池") || len(quotaPair.FindAllString(text, 2)) > 1 {
				break
			}
			_, value, _ := strings.Cut(text, key)
			if f.readField(key, value, field) || row.Is(".stat, tr, dt") {
				break
			}
		}
	}
	return f
}

func parseQuota(doc *goquery.Document) Quota {
	q := Quota{Mode: "unknown"}
	f := personalFigures(doc)
	rate, limit := walletUsage(doc)
	current := cmp.Or(f.rate, rate)
	f.limit = cmp.Or(f.limit, limit)
	used, total := readQuotaPair(current)
	// Only these two personal balances can be combined. Never use pool totals.
	if used == nil {
		su, st := readQuotaPair(f.seat)
		ru, rt := readQuotaPair(f.shared)
		if su != nil && ru != nil {
			used, total = su.Add(su, ru), st.Add(st, rt)
		} else if su != nil && f.noGrant {
			// Before the first grant the portal omits the shared usage pair.
			used, total = su, st
		}
	}
	// Some pages also supply an explicit personal total above the stats.
	if used == nil {
		summary := boardText(doc.Find(".px-used").First())
		used, total = readQuotaPair(summary)
		current = cmp.Or(current, summary)
	}
	if f.limit == "" {
		if match := markerLeft.FindStringSubmatch(cmp.Or(f.marker, doc.Find(".px-meter b").First().AttrOr("style", ""))); match != nil {
			f.limit = match[1]
		}
	}
	if f.limit != "" {
		if threshold, err := strconv.ParseFloat(f.limit, 64); err == nil && threshold <= 100 {
			q.SiteThreshold = &threshold
		}
	}
	if used != nil && total.Sign() > 0 {
		q.Mode, q.Used, q.Total = "exact", quotaDecimal(used), quotaDecimal(total)
		// Truncate the percentage to three decimals for display only.
		scaled := new(big.Rat).Mul(used, big.NewRat(100000, 1))
		scaled.Quo(scaled, total)
		milli := new(big.Int).Quo(scaled.Num(), scaled.Denom())
		q.Rate = quotaDecimal(new(big.Rat).SetFrac(milli, big.NewInt(1000)))
	} else if shown := percentText.FindStringSubmatch(current); used == nil && shown != nil {
		q.Mode, q.Rate = "rounded", &shown[1]
	}
	return q
}

func evaluateQuota(q Quota, threshold float64, followSite bool) Quota {
	q.Threshold = threshold
	if q.SiteThreshold != nil && (followSite || *q.SiteThreshold > threshold) {
		q.Threshold = *q.SiteThreshold
	}
	q.Met, q.Gap = nil, nil
	q.Reason = "未读取到个人额度，无法确认使用率，已暂停领取"
	limit, ok := new(big.Rat).SetString(strconv.FormatFloat(q.Threshold, 'f', -1, 64))
	if !ok {
		return q
	}
	switch {
	case q.Mode == "exact" && q.Used != nil && q.Total != nil:
		used, okUsed := new(big.Rat).SetString(*q.Used)
		total, okTotal := new(big.Rat).SetString(*q.Total)
		if !okUsed || !okTotal || total.Sign() <= 0 || used.Sign() < 0 {
			return q
		}
		// Keep every digit of the raw quota until the final integer ceiling.
		diff := new(big.Rat).Mul(total, limit)
		diff.Quo(diff, big.NewRat(100, 1)).Sub(diff, used)
		met := diff.Sign() <= 0
		q.Met, q.Gap, q.Reason = &met, new(big.Int), ""
		if !met {
			q.Gap.Quo(diff.Num(), diff.Denom())
			if !diff.IsInt() {
				q.Gap.Add(q.Gap, big.NewInt(1))
			}
			gap := q.Gap.String()
			for i := len(gap) - 3; i > 0; i -= 3 {
				gap = gap[:i] + "," + gap[i:]
			}
			q.Reason = fmt.Sprintf("还需使用 %s 积分才能达到领取阈值", gap)
		}
	case q.Mode == "rounded" && q.Rate != nil:
		shown, ok := new(big.Rat).SetString(*q.Rate)
		if !ok {
			return q
		}
		// The displayed value may be rounded or truncated. Reserve one full
		// unit of the last displayed digit, including any trailing zeros.
		_, frac, _ := strings.Cut(*q.Rate, ".")
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(frac))), nil)
		unit := new(big.Rat).SetFrac(big.NewInt(1), scale)
		met := new(big.Rat).Sub(shown, unit).Cmp(limit) >= 0
		switch {
		case met:
			q.Met, q.Reason = &met, ""
		case new(big.Rat).Add(shown, unit).Cmp(limit) <= 0:
			q.Met, q.Reason = &met, "使用率尚未达到领取阈值"
		default:
			q.Reason = "只有官网舍入后的百分比，无法确认是否达标，已暂停领取"
		}
	}
	return q
}

func assess(board *Board, threshold float64, guards map[string]Guard, followSite bool, now time.Time) *Board {
	if board == nil {
		return nil
	}
	// A wallet accepts eligible rewards now. Usage only affects when the
	// portal pays them out, and is not a task threshold or a local setting.
	q := board.Quota
	if board.Wallet == nil {
		q = evaluateQuota(q, threshold, followSite)
	} else if q.SiteThreshold != nil {
		q.Threshold = *q.SiteThreshold
	}
	var initial *InitialGrant
	if board.Initial != nil {
		g := *board.Initial
		if guard, held := guards[initialKey]; held {
			g.CanClaim = false
			g.Reason = "首次额度提交结果待核实，请在官网确认"
			if guard.State == "confirmed" {
				g.Reason = "首次额度已领取，等待官网更新"
			}
		}
		initial = &g
	}
	tasks := slices.Clone(board.Tasks)
	for i := range tasks {
		t := &tasks[i]
		guard, exists := guards[t.ID]
		held := exists && guard.Period == t.Period
		t.Claimed = t.Claimed || held && guard.State == "confirmed"
		t.Guarded = held && !t.Claimed
		checkin := t.ID == "checkin" && t.Category == "daily"
		switch {
		case t.Claimed:
			done := true
			t.Done = &done
			t.Reason = "本周期已领取"
		case t.Guarded:
			t.Reason = "上次提交结果未确认，请在官网核实"
		case t.Period != periodFor(t.Category, now):
			t.Reason = "任务周期已变化，请重新同步"
		case initial != nil:
			t.Reason = "需先领取首次额度"
		case !checkin && (t.Done == nil || !*t.Done):
			t.Reason = cmp.Or(t.Why, t.Status, "无法确认任务完成情况")
		case board.Wallet == nil && (q.Met == nil || !*q.Met):
			t.Reason = q.Reason
		case !t.Enabled:
			t.Reason = cmp.Or(t.Why, "官网当前未开放领取")
		default:
			t.Reason = ""
		}
		t.CanClaim = t.Reason == ""
	}
	return &Board{Quota: q, Wallet: board.Wallet, Initial: initial, Tasks: tasks}
}
