package main

import (
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// A wallet queues rewards independently of the conditions for paying them out.
// Keep the switch token in the campus session, never in a stored snapshot.
type Wallet struct {
	AutoRenew  *bool  `json:"auto_renew"`
	Available  string `json:"available"`
	Pending    string `json:"pending"`
	NextAmount string `json:"next_amount"`
	NextExpiry string `json:"next_expiry"`
	Conditions string `json:"conditions"`
}

// Keep trailing zeros because they determine the precision of a rounded reading.
const walletPercent = `(100(?:\.0+)?|\d{1,2}(?:\.\d+)?)\s*[%％]$`

var (
	walletRate    = regexp.MustCompile(`^` + walletPercent)
	walletMinimum = regexp.MustCompile(`^(?:≥|>=)\s*` + walletPercent)
)

func walletPanel(doc *goquery.Document) *goquery.Selection {
	return doc.Find(".wallet").FilterFunction(func(_ int, panel *goquery.Selection) bool {
		return panel.Closest("template, [hidden], form, .task, [data-cat], .pkg, #px-pool").Length() == 0 &&
			panel.Find(`#wallet-rules, #wallet-history, form[action="/qoder/wallet"]`).Length() > 0
	})
}

// Require the site's explicit enable action and matching switch state. A
// disable action, a generic toggle or ambiguous markup must never be posted.
func renewalSwitch(panel *goquery.Selection) (state *bool, token string) {
	form := panel.Find(`form[action="/qoder/wallet"]`)
	if panel.Length() != 1 || form.Length() != 1 || !strings.EqualFold(form.AttrOr("method", ""), "post") ||
		form.Closest("template, [hidden], [data-task]").Length() != 0 {
		return nil, ""
	}
	button := form.Find("button")
	if button.Length() != 1 || !button.Is(`[type=submit][role=switch][aria-label="自动续领"][name=action]`) {
		return nil, ""
	}
	switch {
	case button.Is(`[aria-checked=true][value=disable]`):
		return new(true), ""
	case button.Is(`[aria-checked=false][value=enable]`) && form.Find("input[name=csrf]").Length() == 1:
		if csrf := submitToken(form); csrf != "" {
			return new(false), csrf
		}
	}
	return nil, ""
}

func readWallet(panel *goquery.Selection) *Wallet {
	state, _ := renewalSwitch(panel)
	next := panel.Find(".w-list .w-item").First()
	w := &Wallet{
		AutoRenew:  state,
		Available:  boardClip(boardText(panel.Find(".w-balance b").First()), 32),
		Pending:    boardClip(boardText(panel.Find(".w-list .w-sum").First()), 32),
		NextAmount: boardClip(boardText(next.Find(".w-value").First()), 32),
		NextExpiry: boardClip(boardText(next.Find("time").First()), 60),
	}
	var rules []string
	for _, row := range panel.Find("#wallet-rules tbody tr").EachIter() {
		label := boardText(row.ChildrenFiltered("th"))
		switch label {
		case "席位已用", "总使用率", "可用额度":
			if _, condition, ok := walletCells(row); ok {
				rules = append(rules, label+" "+boardClip(condition, 32))
			}
		}
	}
	w.Conditions = strings.Join(rules, " · ")
	return w
}

// After signing in, the portal replaces the form with a receipt. The
// neighbouring heading belongs to the payout queue, not the daily task.
func walletCheckin(now time.Time, signed bool) Task {
	status := "今日未签到"
	if signed {
		status = "今日已签到"
	}
	return Task{
		ID: "checkin", Title: "每日签到", Category: "daily", Period: periodFor("daily", now),
		Status: status, Done: &signed, Claimed: signed,
	}
}

func walletCells(row *goquery.Selection) (string, string, bool) {
	headers := row.Closest("table").ChildrenFiltered("thead").Find("th")
	cells := row.Children()
	if headers.Length() != 3 || cells.Length() != 3 || !cells.First().Is("th") {
		return "", "", false
	}
	current, condition := boardText(cells.Eq(1)), boardText(cells.Eq(2))
	switch boardText(headers) {
	case "用量 当前 续领条件":
	case "用量 续领条件 当前":
		current, condition = condition, current
	default:
		return "", "", false
	}
	return current, condition, true
}

// The wallet's seat pair is only part of the balance. Read the total
// percentage and its minimum from their own cells in the renewal table.
func walletUsage(doc *goquery.Document) (rate, limit string) {
	rows := doc.Find(`#wallet-rules table tbody tr, table[aria-label="续领条件"] tbody tr`).FilterFunction(func(_ int, row *goquery.Selection) bool {
		return boardText(row.ChildrenFiltered("th")) == "总使用率" &&
			row.Closest("template, [hidden], form, .task, [data-cat], .pkg, #px-pool").Length() == 0
	})
	if rows.Length() != 1 {
		return "", ""
	}
	current, condition, ok := walletCells(rows)
	if !ok {
		return "", ""
	}
	if walletRate.MatchString(current) {
		rate = current
	}
	if m := walletMinimum.FindStringSubmatch(condition); m != nil {
		limit = m[1]
	}
	return rate, limit
}
