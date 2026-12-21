package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// A transport replacement keeps the real HTTP client, headers, cookies, and
// redirect checks under test without connecting to any external service.
type portalTransport func(*http.Request) (*http.Response, error)

func (f portalTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	return f(r)
}

func mockPortal(t *testing.T, state Storage, respond portalTransport) *campusSession {
	t.Helper()
	s := newSession(&Account{Storage: state}).(*campusSession)
	s.client.Transport = respond
	t.Cleanup(s.Close)
	return s
}

func campusReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func campusRedirect(location string) *http.Response {
	resp := campusReply(http.StatusFound, "")
	resp.Header.Set("Location", location)
	return resp
}

const campusCard = `<div class="task" data-cat="monthly">
  <h3>示例<span class="amt">+1,000</span></h3>
  <span class="tag ok">已完成</span>
  <form data-task="wifi"><input type="hidden" name="csrf" value="form-token">
    <button type="submit">领取</button>
  </form>
</div>`

type fakeCampus struct {
	t            *testing.T
	sms, claimed bool
	calls        []string
}

func (f *fakeCampus) respond(req *http.Request) (*http.Response, error) {
	t := f.t
	t.Helper()
	address := req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
	if address != boardURL && len(req.CookiesNamed("qseat_theme")) != 0 {
		t.Fatal("the board theme must stay off authentication and claim requests")
	}
	if req.Method == "GET" {
		switch address {
		case boardURL:
			if c, err := req.Cookie("qseat_sid"); err != nil || c.Value != "simulated" {
				return campusReply(200, `<a href="/qoder/auth/login">登录</a>`), nil
			}
			html := `<div class="px-used">900 / 1000</div>` + campusCard
			if f.claimed {
				html = strings.Replace(html, "已完成", "本周期已领取", 1)
			}
			return campusReply(200, html), nil
		case authURL:
			return campusRedirect(casOrigin + "/oidc/authorize"), nil
		case casOrigin + "/oidc/authorize":
			return campusRedirect("/cas/login?service=portal"), nil
		case casLogin:
			resp := campusReply(200, casFixture)
			resp.Header.Add("Set-Cookie", "SESSION=test; Path=/; Secure")
			resp.Header.Add("Set-Cookie", "sso=test; Path=/; Domain=.ustc.edu.cn; Secure")
			return resp, nil
		case oidcURL:
			return campusReply(200, `<meta http-equiv="Refresh" content="2;URL=`+callbackURL+`?code=example&amp;state=state">`), nil
		case callbackURL:
			if _, err := req.Cookie("sso"); err != nil {
				t.Fatal("lost transient campus cookie")
			}
			if _, err := req.Cookie("SESSION"); err == nil {
				t.Fatal("forwarded a host-only CAS cookie")
			}
			if req.URL.Query().Get("state") != "state" {
				t.Fatal("dropped OIDC state")
			}
			resp := campusRedirect(boardURL)
			resp.Header.Set("Set-Cookie", "qseat_sid=simulated; Path=/qoder/; HttpOnly; Secure")
			return resp, nil
		}
	}
	if req.Method != "POST" {
		t.Fatal("unexpected request")
	}
	if strings.HasPrefix(address, casOrigin+"/") {
		if c, err := req.Cookie("SESSION"); err != nil || c.Value != "test" || req.Header.Get("Origin") != casOrigin ||
			!strings.HasPrefix(req.Referer(), casLogin) {
			t.Fatal("missing authentication headers")
		}
	}
	switch address {
	case casLogin:
		switch req.PostFormValue("type") {
		case "UsernamePassword":
			if req.PostFormValue("execution") != "form-flow-key" || req.PostFormValue("password") != "2iLLCWQYE0o/taUinzZobg==" {
				t.Fatal("invalid login request")
			}
			f.calls = append(f.calls, "password")
			if f.sms {
				return campusReply(200, smsFixture), nil
			}
		case "smsLogin":
			if req.PostFormValue("execution") != "verify-flow-key" || req.PostFormValue("username") != "test-phone" ||
				req.PostFormValue("password") != "123456" || req.PostFormValue("trustDevice") != "true" {
				t.Fatal("invalid SMS request")
			}
			f.calls = append(f.calls, "verified")
		default:
			t.Fatal("unknown login mode")
		}
		return campusRedirect(oidcURL + "?code=test"), nil
	case claimURL:
		if _, err := req.Cookie("qseat_sid"); err != nil || req.Header.Get("Origin") != worksOrigin || req.Referer() != boardURL ||
			req.PostFormValue("task_id") != "wifi" || req.PostFormValue("csrf") != "form-token" {
			t.Fatal("invalid claim")
		}
		f.claimed = true
		f.calls = append(f.calls, "claim")
		return campusReply(200, `{"ok":true,"amount":1000}`), nil
	}

	var data map[string]any
	if req.Header.Get("Content-Type") != "application/json" || json.NewDecoder(req.Body).Decode(&data) != nil {
		t.Fatal("invalid SMS payload")
	}
	switch address {
	case smsAPI + "getPhoneNumberByUserId":
		if data["userId"] != "user-for-this-session" {
			t.Fatal("invalid user id")
		}
		return campusReply(200, `{"code":200,"data":{"tel":"test-phone"}}`), nil
	case smsAPI + "publicNoToken/sendSmsCode":
		if data["phone"] != "test-phone" || data["businessNo"] != "0008" {
			t.Fatal("invalid recipient")
		}
		f.calls = append(f.calls, "sms")
		return campusReply(200, `{"code":200,"data":{"sendInterval":"90"}}`), nil
	case smsAPI + "checkToken":
		if data["phone"] != "test-phone" || data["delete"] != false {
			t.Fatal("invalid verification")
		}
		if data["token"] != "123456" {
			return campusReply(200, `{"code":412}`), nil
		}
		if data["trustDevice"] != true {
			t.Fatal("lost user trust choice")
		}
		return campusReply(200, `{"code":200}`), nil
	}
	t.Fatal("unexpected URL")
	return nil, nil
}

func TestPortalPasswordReuseRenew(t *testing.T) {
	f := fakeCampus{t: t}
	s := mockPortal(t, Storage{}, f.respond)
	if err := s.Open("DEMO01", "test-only"); err != nil {
		t.Fatal(err)
	}
	board, err := s.ReadBoard(false)
	if err != nil || board.Quota.Mode != "exact" || len(board.Tasks) != 1 || board.Tasks[0].ID != "wifi" {
		t.Fatal("failed to read board", err)
	}
	state := s.Persist()
	if len(state.Cookies) != 2 {
		t.Fatal("expected CAS and TokenWorks cookies")
	}
	restored := mockPortal(t, state, f.respond)
	if err := restored.Open("DEMO01", ""); err != nil {
		t.Fatal(err)
	}
	if err := mockPortal(t, Storage{}, f.respond).Open("DEMO02", ""); err == nil {
		t.Fatal("sessions shared cookies")
	}
	for i := range state.Cookies {
		state.Cookies[i].Expires = float64(time.Now().Unix()) - 1
	}
	renew := mockPortal(t, state, f.respond)
	if err := renew.Open("DEMO01", "test-only"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls, []string{"password", "password"}) {
		t.Fatal(f.calls)
	}
}

func TestPortalCookieCompatibility(t *testing.T) {
	var storage Storage
	if err := json.Unmarshal([]byte(`{"origins":[],"cookies":[
	    {"name":"qseat_sid","value":"simulated","domain":".tokenworks.ustc.edu.cn","path":"/qoder/","expires":-1,"httpOnly":true},
	    {"name":"expired","value":"unused","domain":"id.ustc.edu.cn","path":"/","expires":1234.56},
	    {"name":"other","value":"unused","domain":"other.invalid","path":"/","expires":-1}
	]}`), &storage); err != nil {
		t.Fatal(err)
	}
	s := mockPortal(t, storage, func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Cookie") != "qseat_sid=simulated" {
			t.Fatal("unexpected cookie state")
		}
		resp := campusReply(200, campusCard)
		resp.Header.Set("Set-Cookie", "qseat_sid=deleted; Max-Age=0; Path=/qoder/; Secure")
		return resp, nil
	})
	if err := s.Open("DEMO01", ""); err != nil {
		t.Fatal(err)
	}
	if len(s.Persist().Cookies) != 0 {
		t.Fatal("failed to honor session deletion")
	}
}

func TestPortalFollowsSiteTheme(t *testing.T) {
	for _, theme := range []string{"", "auto", "guild", "pixel", "plain", "future-skin"} {
		state := Storage{}
		if theme != "" {
			state.Cookies = []StoredCookie{{Name: "qseat_theme", Value: theme, Domain: "tokenworks.ustc.edu.cn", Path: "/qoder", Expires: -1}}
		}
		calls := 0
		s := mockPortal(t, state, func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet || campusRoute(req.URL) != boardURL {
				t.Fatal("the helper must not submit a theme selection")
			}
			want := theme
			if calls > 0 {
				want = "next-theme"
			}
			got := req.CookiesNamed("qseat_theme")
			if want == "" && len(got) != 0 || want != "" && (len(got) != 1 || got[0].Value != want) {
				t.Fatalf("overrode site preference %q", want)
			}
			calls++
			r := campusReply(200, campusCard)
			r.Header.Add("Set-Cookie", "qseat_theme=next-theme; Path=/qoder; Secure")
			return r, nil
		})
		if err := s.Open("DEMO01", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReadBoard(true); err != nil || calls != 2 {
			t.Fatal("theme changes must not require extra board requests")
		}
	}
}

func TestPortalInteractiveSMSAndClaim(t *testing.T) {
	f := fakeCampus{t: t, sms: true}
	s := mockPortal(t, Storage{}, f.respond)
	if !errors.Is(s.Open("DEMO01", "test-only"), errVerification) || !s.Deadline().After(time.Now()) {
		t.Fatal("expected pending SMS challenge")
	}
	if !slices.Equal(f.calls, []string{"password"}) || s.Verify("123456", true) == nil {
		t.Fatal("SMS must be explicitly requested")
	}
	if err := s.SendSMS(); err != nil {
		t.Fatal(err)
	}
	if s.SMSWait() < 89 || s.SendSMS() == nil {
		t.Fatal("SMS cooldown missing")
	}
	if err := s.Verify("000000", false); err == nil || strings.Contains(err.Error(), "000000") {
		t.Fatal("accepted or echoed a wrong PIN")
	}
	if err := s.Verify("123456", true); err != nil {
		t.Fatal(err)
	}
	if s.SendSMS() == nil {
		t.Fatal("reused completed challenge")
	}
	state, _ := json.Marshal(s.Persist())
	if strings.Contains(string(state), "test-phone") || strings.Contains(string(state), "123456") {
		t.Fatal("saved verification details")
	}
	result, err := s.Claim("wifi")
	if err != nil || !result.OK || result.Amount != 1000 {
		t.Fatal("failed claim", err)
	}
	board, err := s.ReadBoard(true)
	if err != nil || !board.Tasks[0].Claimed {
		t.Fatal("task still available after claim", err)
	}
	if !slices.Equal(f.calls, []string{"password", "sms", "verified", "claim"}) {
		t.Fatal(f.calls)
	}
}

func TestPortalSMSExpiresAndLimitsAttempts(t *testing.T) {
	f := fakeCampus{t: t, sms: true}
	s := mockPortal(t, Storage{}, f.respond)
	if !errors.Is(s.Open("DEMO01", "test-only"), errVerification) || s.SendSMS() != nil {
		t.Fatal("expected challenge")
	}
	for range 3 {
		if s.Verify("000000", false) == nil {
			t.Fatal("wrong PIN accepted")
		}
	}
	if s.Verify("123456", true) == nil {
		t.Fatal("no attempt limit")
	}
	s.deadline = time.Now().Add(-time.Second)
	s.nextSMS = time.Time{}
	if s.SendSMS() == nil || s.Verify("123456", true) == nil {
		t.Fatal("accepted expired challenge")
	}
}

func TestPortalRedirectGuard(t *testing.T) {
	for _, dest := range []string{
		"http://id.ustc.edu.cn/cas/login", "https://id.ustc.edu.cn.other.invalid/cas/login",
		"https://id.ustc.edu.cn@untrusted.invalid/cas/login", "https://id.ustc.edu.cn:8443/cas/login", claimURL,
	} {
		s := mockPortal(t, Storage{}, func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != boardURL {
				t.Fatal("followed unsafe redirect")
			}
			return campusRedirect(dest), nil
		})
		if err := s.Open("DEMO01", "test-only"); err == nil {
			t.Fatal("accepted unsafe redirect")
		}
	}
}

func TestPortalStopsOnUnexpectedLogin(t *testing.T) {
	for _, scenario := range []string{"captcha", "replay", "outside", "bad_url", "invalid", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			attempts := 0
			s := mockPortal(t, Storage{}, func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case boardURL:
					return campusRedirect(casLogin), nil
				case oidcURL:
					dest := "https://other.invalid/"
					if scenario == "bad_url" {
						dest = "https://[PRIVATE/"
					}
					return campusReply(200, `<meta http-equiv="refresh" content="1;url=`+dest+`">`), nil
				case casLogin:
					if req.Method == "GET" {
						body := casFixture
						if scenario == "captcha" {
							body += `<span id="captcha-url">private</span>`
						}
						return campusReply(200, body), nil
					}
					attempts++
					switch scenario {
					case "timeout":
						return nil, errors.New("PRIVATE")
					case "replay":
						resp := campusRedirect(casLogin)
						resp.StatusCode = 307
						return resp, nil
					case "outside", "bad_url":
						return campusRedirect(oidcURL), nil
					default:
						return campusReply(200, casFixture+`<div id="login-error-code">PRIVATE</div>`), nil
					}
				}
				t.Fatal("followed unsafe redirect")
				return nil, nil
			})
			err := s.Open("DEMO01", "test-only")
			if err == nil || strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), "test-only") {
				t.Fatal("missing or unsanitized error")
			}
			if (scenario == "captcha" && attempts != 0) || (scenario != "captcha" && attempts != 1) {
				t.Fatal("unexpected credential replay")
			}
		})
	}
}

func TestPortalInitialClaim(t *testing.T) {
	posts := 0
	s := mockPortal(t, Storage{}, func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" || req.URL.String() != claimURL || req.ParseForm() != nil ||
			!req.PostForm.Has("task_id") || req.PostForm.Get("task_id") != "" || req.PostForm.Get("csrf") != "initial-token" {
			t.Fatal("expected just the separate initial grant form")
		}
		posts++
		return campusReply(200, `{"ok":true,"amount":2000}`), nil
	})
	for _, page := range []string{
		fullSeat + strings.Replace(initialOffer, "首笔", "其他", 1),
		fullSeat + strings.Replace(initialOffer, `data-task=""`, "", 1),
		fullSeat + strings.Replace(initialOffer, "initial-token", "", 1),
		fullSeat + strings.Replace(initialOffer, "<button ", "<button disabled ", 1),
		fullSeat + strings.Replace(initialOffer, "next go", "next", 1),
		fullSeat + initialOffer + initialOffer,
		strings.Replace(fullSeat, "3,000", "2,999.9", 1) + initialOffer,
		initialOffer,
	} {
		s.board = page + campusCard
		if _, err := s.ClaimInitial(); err == nil || posts != 0 {
			t.Fatal("submitted an unavailable or ambiguous initial grant")
		}
	}
	s.board = fullSeat + initialOffer + campusCard
	for _, id := range []string{"", "wifi", initialKey} {
		if _, err := s.Claim(id); err == nil || posts != 0 {
			t.Fatal("ordinary task submission bypassed the initial lock")
		}
	}
	result, err := s.ClaimInitial()
	if err != nil || !result.OK || result.Amount != 2000 || posts != 1 {
		t.Fatal("failed to submit the initial grant")
	}
}

func TestPortalClaimChecks(t *testing.T) {
	posted := 0
	s := mockPortal(t, Storage{}, func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != claimURL || req.Method != "POST" {
			t.Fatal("followed a claim redirect")
		}
		posted++
		return campusRedirect("https://other.invalid/"), nil
	})
	for _, html := range []string{
		strings.Replace(campusCard, "<button ", "<button disabled ", 1),
		strings.Replace(campusCard, "form-token", "", 1),
		campusCard + campusCard,
	} {
		s.board = html
		if _, err := s.Claim("wifi"); err == nil || posted != 0 {
			t.Fatal("submitted disabled or ambiguous form")
		}
	}
	s.board = campusCard
	if _, err := s.Claim("wifi"); err == nil || posted != 1 {
		t.Fatal("followed redirect or replayed claim")
	}
}

func TestPortalOnlyExplicitRefusalsAreRetryable(t *testing.T) {
	for _, tc := range []struct {
		status    int
		body      string
		retryable bool
	}{
		{200, `{"ok":false,"reason":"not_done"}`, true},
		{409, `{"ok":false,"reason":"not_done"}`, true},
		{503, `{"ok":false,"reason":"not_done"}`, false},
		{200, `{"ok":false,"reason":"unknown"}`, false},
		{200, `{"reason":"not_done"}`, false},
		{403, `{"ok":true}`, false},
		{200, `<html>unknown</html>`, false},
	} {
		s := mockPortal(t, Storage{}, func(req *http.Request) (*http.Response, error) { return campusReply(tc.status, tc.body), nil })
		s.board = campusCard
		result, err := s.Claim("wifi")
		if (err == nil) != tc.retryable || result.OK || (tc.retryable && result.Reason == "") {
			t.Errorf("unexpected claim result for %v", tc)
		}
	}
}
