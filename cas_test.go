package main

import (
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

const casFixture = `
<div id="current-login-type">UsernamePassword</div>
<div id="login-rule-type">normal</div>
<div id="login-page-flowkey">form-flow-key</div>
<div id="login-croypto">AAECAwQFBgcICQoLDA0ODw==</div>
<div id="recaptchaVendor">system</div>
<div id="riskSystemSwitch">USTC</div>
<div id="targetSystem">sso</div><div id="siteId">example</div>`

const smsFixture = `
<div id="current-login-type">smsLogin</div>
<div id="second-auth-user-id">DEMO01</div>
<div id="login-page-flowkey">verify-flow-key</div>
<div id="user-object-id">user-for-this-session</div>`

func authFixture(t *testing.T, html string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestCASPasswordForm(t *testing.T) {
	form, err := casPasswordForm(authFixture(t, casFixture), "DEMO01", "test-only")
	if err != nil {
		t.Fatal(err)
	}
	// Test-only input and expected form value from the prior implementation.
	if form.Get("password") != "2iLLCWQYE0o/taUinzZobg==" || strings.Contains(form.Encode(), "test-only") ||
		form.Get("username") != "DEMO01" || form.Get("execution") != "form-flow-key" ||
		form.Get("riskEngine") != "true" || form.Get("siteId") != "example" || form.Get("targetSystem") != "sso" {
		t.Fatal("unexpected CAS form")
	}
	if _, err := casPasswordForm(authFixture(t, casFixture), "DEMO01", ""); err == nil {
		t.Error("submitted an empty password")
	}
	for _, html := range []string{
		"",
		casFixture + `<span id="login-error-msg">private</span>`,
		casFixture + `<span id="captcha-url">private</span>`,
		casFixture + `<span id="sso-second">true</span>`,
		strings.Replace(casFixture, "AAECAwQFBgcICQoLDA0ODw==", "bad", 1),
		strings.Replace(casFixture, "normal", "unknown", 1),
		strings.Replace(casFixture, "system", "other", 1),
	} {
		if _, err := casPasswordForm(authFixture(t, html), "DEMO01", "test-only"); err == nil || strings.Contains(err.Error(), "private") {
			t.Error("unexpected password attempt or private error")
		}
	}
}

func TestCASSecondFactor(t *testing.T) {
	if c, err := readSMSChallenge(authFixture(t, casFixture)); err != nil || c != nil {
		t.Fatal("password page should not request SMS")
	}
	for _, html := range []string{smsFixture, strings.Replace(smsFixture, "smsLogin", "choose", 1) + `<span>smsLogin</span>`} {
		c, err := readSMSChallenge(authFixture(t, html))
		if err != nil || c == nil || c.objectID != "user-for-this-session" || c.form("123456", false).Get("trustDevice") != "false" {
			t.Fatal("SMS form missing or device trusted by default")
		}
	}
	for _, html := range []string{
		smsFixture + `<span id="captcha-url">private</span>`,
		strings.Replace(smsFixture, "smsLogin", "webauthn", 1) + `<div id="secondSmsLoginForm"></div>`,
	} {
		if c, err := readSMSChallenge(authFixture(t, html)); c != nil || err == nil {
			t.Error("unsupported additional verification should pause")
		}
	}
}
