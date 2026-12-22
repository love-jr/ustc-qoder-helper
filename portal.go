package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const (
	worksOrigin   = "https://tokenworks.ustc.edu.cn"
	boardURL      = worksOrigin + "/qoder/"
	authURL       = boardURL + "auth/login"
	callbackURL   = boardURL + "auth/callback"
	oidcURL       = casOrigin + "/oidc/callback"
	claimURL      = boardURL + "api/claim"
	walletURL     = boardURL + "wallet"
	formType      = "application/x-www-form-urlencoded"
	maxPortalBody = 4 << 20
)

// Persist only session cookies for the two allowed hosts.
type Storage struct {
	Cookies []StoredCookie `json:"cookies"`
}

type StoredCookie struct {
	Name    string  `json:"name"`
	Value   string  `json:"value"`
	Domain  string  `json:"domain"`
	Path    string  `json:"path"`
	Expires float64 `json:"expires"`
	Secure  bool    `json:"secure"`
}

// The standard jar handles matching. Keep a per-account copy of path and
// expiry because Jar.Cookies intentionally omits them.
type campusJar struct {
	*cookiejar.Jar
	saved []StoredCookie
}

func restoreCookies(state Storage) *campusJar {
	jar, _ := cookiejar.New(nil)
	j := &campusJar{Jar: jar}
	for _, item := range state.Cookies {
		host := strings.ToLower(strings.TrimPrefix(item.Domain, "."))
		if host != "tokenworks.ustc.edu.cn" && host != "id.ustc.edu.cn" {
			continue
		}
		c := &http.Cookie{Name: item.Name, Value: item.Value, Path: item.Path, Secure: true}
		if item.Expires > 0 {
			c.Expires = time.Unix(int64(item.Expires), 0)
		}
		if c.Valid() == nil {
			j.SetCookies(&url.URL{Scheme: "https", Host: host, Path: "/"}, []*http.Cookie{c})
		}
	}
	return j
}

func (j *campusJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	host := u.Hostname()
	now := time.Now()
	for _, c := range cookies {
		domain := strings.TrimPrefix(c.Domain, ".")
		if strings.EqualFold(domain, "ustc.edu.cn") {
			// Honor campus-wide SSO cookies only during this login flow.
			j.Jar.SetCookies(u, []*http.Cookie{c})
			continue
		}
		if domain != "" && !strings.EqualFold(domain, host) {
			continue
		}
		path := c.Path
		if !strings.HasPrefix(path, "/") {
			path = "/"
			if i := strings.LastIndexByte(u.Path, '/'); i > 0 {
				path = u.Path[:i]
			}
		}
		j.Jar.SetCookies(u, []*http.Cookie{c})
		j.saved = slices.DeleteFunc(j.saved, func(old StoredCookie) bool {
			return old.Name == c.Name && old.Domain == host && old.Path == path
		})
		expires := c.Expires
		if c.MaxAge > 0 {
			expires = now.Add(time.Duration(c.MaxAge) * time.Second)
		}
		if c.MaxAge < 0 || (!expires.IsZero() && !expires.After(now)) {
			continue
		}
		item := StoredCookie{Name: c.Name, Value: c.Value, Domain: host, Path: path, Secure: true, Expires: -1}
		if !expires.IsZero() {
			item.Expires = float64(expires.Unix())
		}
		j.saved = append(j.saved, item)
	}
}

type campusSession struct {
	client            *http.Client
	jar               *campusJar
	deadline, nextSMS time.Time
	challenge         *smsChallenge
	referrer, board   string
}

func newSession(a *Account) session {
	jar := restoreCookies(a.Storage)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &campusSession{jar: jar, client: &http.Client{
		Transport:     transport,
		Jar:           jar,
		Timeout:       25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (s *campusSession) Persist() Storage {
	state := Storage{}
	now := float64(time.Now().Unix())
	for _, c := range s.jar.saved {
		if c.Expires < 0 || c.Expires > now {
			state.Cookies = append(state.Cookies, c)
		}
	}
	return state
}

func (s *campusSession) Close() {
	s.client.CloseIdleConnections()
	s.client.Jar, s.jar, s.challenge = nil, nil, nil
	s.board, s.referrer = "", ""
}

type campusResponse struct {
	status   int
	location string
	body     []byte
}

// Authentication and claim posts are never replayed. Never propagate
// request URLs, server responses or credentials in a user-visible error.
func (s *campusSession) request(address, contentType, payload string) (campusResponse, error) {
	var result campusResponse
	method := http.MethodGet
	var body io.Reader
	if contentType != "" {
		method, body = http.MethodPost, strings.NewReader(payload)
	}
	req, err := http.NewRequest(method, address, body)
	if err != nil {
		return result, errors.New("请求地址异常")
	}
	req.Header.Set("User-Agent", "USTC-Qoder-Helper (Go HTTP client)")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	if method == http.MethodPost {
		origin, referrer := casOrigin, s.referrer
		if address == claimURL || address == walletURL {
			origin, referrer = worksOrigin, boardURL
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Referer", referrer)
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return result, errors.New("访问校园服务失败")
	}
	defer resp.Body.Close()
	result.status = resp.StatusCode
	result.location = resp.Header.Get("Location")
	result.body, err = io.ReadAll(io.LimitReader(resp.Body, maxPortalBody+1))
	if err != nil || len(result.body) > maxPortalBody {
		return campusResponse{}, errors.New("校园服务响应异常")
	}
	return result, nil
}

func campusRoute(u *url.URL) string {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return ""
	}
	route := u.Scheme + "://" + u.Host + u.EscapedPath()
	switch route {
	case boardURL, authURL, callbackURL, casLogin, oidcURL, casOrigin + "/oidc/authorize",
		casOrigin + "/cas/oidc/authorize", casOrigin + "/cas/oauth2.0/callbackAuthorize":
		return route
	}
	return ""
}

type campusPage struct {
	address, route string
	body           []byte
	doc            *goquery.Document
}

func redirectOIDC(current *url.URL, doc *goquery.Document) (*url.URL, error) {
	tag := doc.Find("meta[http-equiv]").FilterFunction(func(_ int, s *goquery.Selection) bool {
		return strings.EqualFold(s.AttrOr("http-equiv", ""), "refresh")
	}).First()
	_, dest, _ := strings.Cut(tag.AttrOr("content", ""), ";")
	key, value, ok := strings.Cut(dest, "=")
	next, err := current.Parse(strings.Trim(strings.TrimSpace(value), "'\""))
	if !ok || !strings.EqualFold(strings.TrimSpace(key), "url") || err != nil || campusRoute(next) != callbackURL {
		return nil, needLogin("统一认证返回地址异常")
	}
	return next, nil
}

func (s *campusSession) navigate(start string, form url.Values) (*campusPage, error) {
	u, err := url.Parse(start)
	if err != nil {
		return nil, needLogin("无效的认证地址")
	}
	for range 12 {
		route := campusRoute(u)
		if route == "" {
			return nil, needLogin("登录跳转地址未识别，已停止请求，请在官网确认")
		}
		contentType, payload := "", ""
		if form != nil {
			if u.String() != casLogin {
				return nil, needLogin("无效的认证表单地址")
			}
			contentType, payload = formType, form.Encode()
		}
		resp, err := s.request(u.String(), contentType, payload)
		if err != nil {
			return nil, err
		}
		switch resp.status {
		case 301, 302, 303, 307, 308:
			if resp.location == "" || (form != nil && (resp.status == 307 || resp.status == 308)) {
				return nil, needLogin("登录重定向异常，已停止提交")
			}
			form = nil
			u, err = u.Parse(resp.location)
			if err != nil {
				return nil, needLogin("无效的登录跳转地址")
			}
			continue
		case 401, 403, 429:
			return nil, needLogin("访问受限，请在官网确认登录状态后再试")
		case 200:
		default:
			return nil, portalError("校园服务暂时不可用，请稍后重试")
		}
		doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.body))
		if err != nil {
			return nil, portalError("校园服务响应无法识别")
		}
		if route == oidcURL {
			// CAS finishes this redirect using an HTML meta refresh.
			u, err = redirectOIDC(u, doc)
			if err != nil {
				return nil, err
			}
			continue
		}
		return &campusPage{address: u.String(), route: route, body: resp.body, doc: doc}, nil
	}
	return nil, needLogin("统一认证重定向次数过多，请在官网确认")
}

func (s *campusSession) acceptBoard(page *campusPage) bool {
	if page.route != boardURL || page.doc.Find("a[href='/qoder/auth/login']").Length() > 0 {
		return false
	}
	s.board = string(page.body)
	return true
}

func (s *campusSession) Open(username, password string) error {
	page, err := s.navigate(boardURL, nil)
	if err != nil {
		return err
	}
	if s.acceptBoard(page) {
		return nil
	}
	if page.route == boardURL {
		page, err = s.navigate(authURL, nil)
		if err != nil {
			return err
		}
	}
	// Inspect the first challenge, then allow at most one password submission.
	for step := range 2 {
		if s.acceptBoard(page) {
			return nil
		}
		if page.route != casLogin {
			return needLogin("未识别统一认证页面，请在官网确认")
		}
		s.referrer = page.address
		challenge, err := readSMSChallenge(page.doc)
		if err != nil {
			return err
		}
		if challenge != nil {
			s.challenge = challenge
			s.deadline = time.Now().Add(challengeTTL)
			return errVerification
		}
		if step == 1 {
			break
		}
		form, err := casPasswordForm(page.doc, username, password)
		if err != nil {
			return err
		}
		page, err = s.navigate(casLogin, form)
		if err != nil {
			return needLogin("本次认证结果未知，请稍后手动同步")
		}
	}
	return needLogin("统一认证未通过或需要额外验证，请在官网确认后再试")
}

func (s *campusSession) ReadBoard(refresh bool) (*Board, error) {
	if refresh {
		s.board = ""
		page, err := s.navigate(boardURL, nil)
		if err != nil {
			return nil, err
		}
		if !s.acceptBoard(page) {
			return nil, needLogin("会话已过期，请重新同步")
		}
	}
	if s.board == "" {
		return nil, needLogin("未能进入任务看板")
	}
	board, err := parseBoard(s.board, time.Now())
	if err != nil {
		return nil, portalError(err.Error())
	}
	return board, nil
}

// Submit only to the fixed wallet endpoint. The form can redirect, but
// only a fresh GET of the board confirms the setting and supplies new tokens.
func (s *campusSession) EnableRenewal() (*Board, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(s.board))
	if err != nil {
		return nil, portalError("无法读取官网续领设置")
	}
	_, token := renewalSwitch(walletPanel(doc))
	if token == "" {
		return nil, portalError("未找到可用的自动续领开关")
	}
	s.board = ""
	payload := url.Values{"action": {"enable"}, "csrf": {token}}
	if _, err := s.request(walletURL, formType, payload.Encode()); err != nil {
		return nil, portalError("自动续领开启结果未知，请重新同步核实")
	}
	return s.ReadBoard(true)
}

// Only explicit site refusals allow a later retry. Unknown results must
// keep the pending entry in the account's duplicate-submission guard.
var claimRejections = map[string]string{
	"not_done":             "官网暂未查到任务完成记录",
	"unavailable":          "任务核验服务暂时不可用",
	"task_already_claimed": "官网提示已经领过",
	"checked_in_today":     "今天已签到",
	"slots_gone":           "今日名额已用尽",
	"wallet_paused":        "官网已暂停额度发放",
	"grant_pending":        "上一笔额度正在确认到账，请稍后再试",
	"qoder_error":          "官网发放失败，额度未改变",
	"qoder_unavailable":    "额度服务暂时不可用",
	"person_cap":           "已达到个人额度上限",
	"pool_frozen":          "共享池暂停发放",
	"daily_limit":          "今日额度已发完",
	"no_cycle":             "当前未开放领取",
	"budget_spent":         "本批额度已用尽",
	"csrf":                 "官网页面已过期",
}

func (s *campusSession) ClaimInitial() (ClaimResult, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(s.board))
	if err != nil {
		return ClaimResult{}, portalError("首次额度表单已变更，请刷新")
	}
	_, token := readInitial(doc)
	if token == "" {
		return ClaimResult{}, portalError("首次额度入口不可用，请刷新")
	}
	return s.submitClaim("", token)
}

func (s *campusSession) Claim(id string) (ClaimResult, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(s.board))
	if err != nil || !boardID.MatchString(id) {
		return ClaimResult{}, portalError("领取表单已变更，请刷新")
	}
	if initial, _ := readInitial(doc); initial != nil {
		return ClaimResult{}, portalError("需先领取首次额度")
	}
	forms := doc.Find("form[data-task]").FilterFunction(func(_ int, f *goquery.Selection) bool {
		return f.AttrOr("data-task", "") == id
	})
	var token string
	switch {
	case forms.Length() == 1:
		token = submitToken(forms.First())
	case forms.Length() > 1 && id == "checkin":
		// The wallet balance and the task card can both offer the daily
		// check-in. The site submits it once; accept the second entry only
		// when every enabled form carries the same token.
		for _, f := range forms.EachIter() {
			next := submitToken(f)
			if next == "" {
				continue
			}
			if token != "" && token != next {
				return ClaimResult{}, portalError("领取表单已变更，请刷新")
			}
			token = next
		}
	default:
		return ClaimResult{}, portalError("领取表单已变更，请刷新")
	}
	if token == "" {
		return ClaimResult{}, portalError("领取入口不可用，请刷新")
	}
	return s.submitClaim(id, token)
}

func (s *campusSession) submitClaim(id, token string) (ClaimResult, error) {
	payload := url.Values{"task_id": {id}, "csrf": {token}}
	resp, err := s.request(claimURL, formType, payload.Encode())
	if err != nil {
		return ClaimResult{}, err
	}
	success := resp.status/100 == 2
	if !success && resp.status/100 != 4 {
		return ClaimResult{}, portalError("领取结果未知，请核实")
	}
	var result struct {
		OK     *bool           `json:"ok"`
		Amount json.RawMessage `json:"amount"`
		Reason string          `json:"reason"`
	}
	if json.Unmarshal(resp.body, &result) != nil || result.OK == nil {
		return ClaimResult{}, portalError("官网响应格式无法识别")
	}
	if success && *result.OK {
		amount := strings.Trim(string(result.Amount), "\"")
		var n uint64
		if len(amount) <= 9 {
			n, _ = strconv.ParseUint(amount, 10, 32)
		}
		out := ClaimResult{OK: true, Amount: int64(n)}
		switch result.Reason {
		case "saved", "sold_out":
			out.Outcome = result.Reason
		}
		return out, nil
	}
	if reason, ok := claimRejections[result.Reason]; !*result.OK && ok {
		return ClaimResult{Reason: reason}, nil
	}
	return ClaimResult{}, portalError("官网未明确返回领取结果")
}
