package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const (
	casOrigin    = "https://id.ustc.edu.cn"
	casLogin     = casOrigin + "/cas/login"
	smsAPI       = casOrigin + "/cas/api/protected/sms/"
	challengeTTL = 10 * time.Minute
)

func casField(doc *goquery.Document, id string) string {
	return strings.TrimSpace(doc.Find("#" + id).First().Text())
}

// CAS expects Base64-encoded AES-ECB with PKCS#7 padding and a per-form
// key. This encoding is only for protocol compatibility, always over HTTPS.
func encodeCASField(block cipher.Block, value string) string {
	n := aes.BlockSize - len(value)%aes.BlockSize
	data := append([]byte(value), bytes.Repeat([]byte{byte(n)}, n)...)
	for i := 0; i < len(data); i += aes.BlockSize {
		block.Encrypt(data[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	return base64.StdEncoding.EncodeToString(data)
}

func casPasswordForm(doc *goquery.Document, username, password string) (url.Values, error) {
	if casField(doc, "login-error-code") != "" || casField(doc, "login-error-msg") != "" {
		return nil, needLogin("统一认证未通过，请在官网确认登录要求")
	}
	rule, vendor := casField(doc, "login-rule-type"), casField(doc, "recaptchaVendor")
	if casField(doc, "current-login-type") != "UsernamePassword" ||
		(rule != "" && rule != "normal") || (vendor != "" && vendor != "system") ||
		casField(doc, "sso-second") != "" || casField(doc, "captcha-url") != "" {
		return nil, needLogin("统一认证需要额外验证，请先在官网处理")
	}
	flow := casField(doc, "login-page-flowkey")
	encoded := casField(doc, "login-croypto")
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 16 || flow == "" {
		return nil, needLogin("未识别统一认证登录表单，请在官网确认")
	}
	if password == "" {
		return nil, needLogin("会话已失效，请输入统一认证密码")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, needLogin("统一认证表单异常，请在官网确认")
	}
	form := url.Values{
		"username": {username}, "type": {"UsernamePassword"},
		"_eventId": {"submit"}, "geolocation": {""},
		"execution": {flow}, "captcha_code": {""}, "croypto": {encoded},
		"password":        {encodeCASField(block, password)},
		"captcha_payload": {encodeCASField(block, "{}")},
	}
	if casField(doc, "riskSystemSwitch") == "USTC" {
		// Report unavailable browser device data. The university decides
		// which interactive verification steps are required.
		form.Set("risk_payload", encodeCASField(block, "{\"error\":true}"))
		form.Set("targetSystem", casField(doc, "targetSystem"))
		form.Set("siteId", casField(doc, "siteId"))
		form.Set("riskEngine", "true")
	}
	return form, nil
}

type smsChallenge struct {
	execution, phone, objectID string
	tries                      int
}

func readSMSChallenge(doc *goquery.Document) (*smsChallenge, error) {
	flow, method := casField(doc, "login-page-flowkey"), casField(doc, "current-login-type")
	phone, objectID := casField(doc, "phone-number"), casField(doc, "user-object-id")
	if flow == "" || (phone == "" && objectID == "") {
		return nil, nil
	}
	second := casField(doc, "second-auth-user-id") != "" || casField(doc, "sso-second") != ""
	sms := method == "smsLogin" || doc.Find("#secondSmsLoginForm").Length() > 0
	if second && !sms {
		doc.Find("*").EachWithBreak(func(_ int, s *goquery.Selection) bool {
			sms = strings.TrimSpace(s.Text()) == "smsLogin"
			return !sms
		})
	}
	if !sms && !(second && phone != "") {
		return nil, nil
	}
	if casField(doc, "captcha-url") != "" || method == "otpLogin" || method == "webauthn" {
		return nil, needLogin("统一认证要求其他验证方式，请在官网处理")
	}
	return &smsChallenge{execution: flow, phone: phone, objectID: objectID}, nil
}

func (c *smsChallenge) form(pin string, trust bool) url.Values {
	return url.Values{
		"username": {c.phone}, "password": {pin}, "type": {"smsLogin"},
		"_eventId": {"submit"}, "geolocation": {""},
		"execution": {c.execution}, "captcha_code": {""},
		"trustDevice": {strconv.FormatBool(trust)},
	}
}

type smsReply struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
}

func (s *campusSession) requestSMS(action string, payload map[string]any) (smsReply, error) {
	var reply smsReply
	data, err := json.Marshal(payload)
	if err != nil {
		return reply, portalError("短信验证请求异常")
	}
	resp, err := s.request(smsAPI+action, "application/json", string(data))
	if err != nil {
		return reply, err
	}
	if resp.status != http.StatusOK {
		return reply, needLogin("短信验证服务不可用，请在官网确认登录状态")
	}
	if json.Unmarshal(resp.body, &reply) != nil || reply.Code == 0 {
		return reply, needLogin("短信验证接口响应未识别，请在官网确认")
	}
	return reply, nil
}

func (s *campusSession) Deadline() time.Time { return s.deadline }

func (s *campusSession) SMSWait() int {
	return max(0, int(math.Ceil(time.Until(s.nextSMS).Seconds())))
}

func (s *campusSession) activeSMS() (*smsChallenge, error) {
	if s.challenge == nil || !time.Now().Before(s.deadline) {
		return nil, needLogin("验证已过期，请重新同步")
	}
	return s.challenge, nil
}

// SendSMS is only called after an explicit user request.
func (s *campusSession) SendSMS() error {
	c, err := s.activeSMS()
	if err != nil {
		return err
	}
	if s.SMSWait() > 0 {
		return portalError("请稍后再获取验证码")
	}
	if c.phone == "" || strings.Contains(c.phone, "*") {
		if c.objectID == "" {
			return needLogin("未识别绑定手机号，请在官网确认")
		}
		info, err := s.requestSMS("getPhoneNumberByUserId", map[string]any{"userId": c.objectID})
		if err != nil {
			return err
		}
		var details struct {
			Tel string `json:"tel"`
		}
		if info.Code != 200 || json.Unmarshal(info.Data, &details) != nil || details.Tel == "" || strings.Contains(details.Tel, "*") {
			return needLogin("无法读取本次认证的绑定手机号，请在官网确认")
		}
		c.phone = details.Tel
	}

	// A timeout does not prove the school failed to send a message.
	sentAt := time.Now()
	s.nextSMS = sentAt.Add(time.Minute)
	result, err := s.requestSMS("publicNoToken/sendSmsCode", map[string]any{"phone": c.phone, "businessNo": "0008"})
	if err != nil {
		return err
	}
	if result.Code != 200 {
		return portalError("学校未确认短信发送，请稍后再试或在官网确认")
	}
	var options struct {
		SendInterval json.Number `json:"sendInterval"`
	}
	if json.Unmarshal(result.Data, &options) == nil {
		if seconds, err := options.SendInterval.Int64(); err == nil {
			seconds = max(60, min(int64(challengeTTL/time.Second), seconds))
			s.nextSMS = sentAt.Add(time.Duration(seconds) * time.Second)
		}
	}
	return nil
}

func (s *campusSession) Verify(pin string, trust bool) error {
	c, err := s.activeSMS()
	if err != nil {
		return err
	}
	if s.nextSMS.IsZero() {
		return portalError("请先获取短信验证码")
	}
	if c.tries >= 3 {
		return needLogin("验证尝试次数过多，请重新同步")
	}
	c.tries++
	result, err := s.requestSMS("checkToken", map[string]any{
		"phone": c.phone, "token": pin, "delete": false, "trustDevice": trust,
	})
	if err != nil {
		return err
	}
	if result.Code != 200 {
		return portalError("验证码未通过，请核对或重新获取")
	}
	page, err := s.navigate(casLogin, c.form(pin, trust))
	if err != nil {
		return needLogin("本次认证结果未知，请稍后手动同步")
	}
	if s.acceptBoard(page) {
		s.challenge = nil
		return nil
	}
	if page.route == casLogin {
		next, err := readSMSChallenge(page.doc)
		if err != nil {
			return err
		}
		if next != nil {
			next.tries = c.tries
			s.challenge, s.referrer = next, page.address
			return portalError("短信验证未完成，请重新检查验证码")
		}
	}
	return needLogin("统一认证未完成，请在官网确认后重新同步")
}
