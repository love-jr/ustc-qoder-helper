package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWebAPI(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "")
	dir := t.TempDir()
	campus := fakeCampus{t: t, sms: true}
	start := func() http.Handler {
		v, accounts, err := openVault(dir)
		if err != nil {
			t.Fatal(err)
		}
		h := newHelper(v, accounts)
		h.open = func(a *Account) session {
			s := newSession(a).(*campusSession)
			s.client.Transport = portalTransport(campus.respond)
			return s
		}
		return h.handler()
	}
	handler := start()
	call := func(method, path, data string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://helper"+path, strings.NewReader(data))
		req.Header.Set("X-Qoder-UI", "1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://helper")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != code || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("unexpected status %d at %s", w.Code, path)
		}
		raw := w.Body.String()
		if strings.HasPrefix(path, "/api/") {
			for _, secret := range []string{"test-only", "test-phone", "123456", "simulated", "form-token", `"password"`, `"storage"`} {
				if strings.Contains(raw, secret) {
					t.Fatal("sensitive field exposed")
				}
			}
		}
		return raw
	}
	if !strings.Contains(call("GET", "/", "", 200), "/static/app.js") || !strings.Contains(call("GET", "/static/app.js", "", 200), "auto_invite") {
		t.Fatal("static dashboard not embedded")
	}
	call("GET", "/healthz", "", 200)
	if strings.TrimSpace(call("GET", "/api/accounts", "", 200)) != "[]" {
		t.Fatal("account list must start empty")
	}
	call("POST", "/api/accounts", `{"username":"DEMO01","password":"test-only","threshold":101}`, 422)
	cred := `{"username":"demo01","password":"test-only"}`
	var result view
	raw := call("POST", "/api/accounts", cred, 200)
	if json.Unmarshal([]byte(raw), &result) != nil || result.State != "otp" || !result.HasPassword || result.AutoMonthly || result.AutoInvite || result.Username != "DEMO01" {
		t.Fatal("wrong login or defaults")
	}
	path := "/api/accounts/" + result.ID
	call("POST", "/api/accounts", cred, 409)
	call("POST", path+"/sms", "{}", 200)
	call("POST", path+"/verify", `{"pin":"invalid"}`, 422)
	call("POST", path+"/verify", `{"pin":"000000"}`, 200)
	raw = call("POST", path+"/verify", `{"pin":"123456","trust":true}`, 200)
	if json.Unmarshal([]byte(raw), &result) != nil || result.State != "online" || !result.Snapshot.Tasks[0].CanClaim {
		t.Fatal("failed to verify")
	}
	call("PUT", path, `{"interval":-1}`, 422)
	call("PUT", path, `{"interval":0}`, 422)
	call("PUT", path, `{"interval":1441}`, 422)
	call("PUT", path, `{"interval":0.5}`, 422)
	call("PUT", path, `{"auto_monthly":true,"auto_invite":true,"auto_daily":false,"interval":1}`, 200)
	saved, err := os.ReadFile(filepath.Join(dir, result.ID+".account"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"DEMO01", "test-only", "simulated", "wifi", "123456"} {
		if bytes.Contains(saved, []byte(secret)) {
			t.Fatal("found plaintext data")
		}
	}
	handler = start()
	raw = call("POST", path+"/sync", "{}", 200)
	if json.Unmarshal([]byte(raw), &result) != nil || !result.AutoMonthly || !result.AutoInvite || result.AutoDaily || result.State != "online" {
		t.Fatal("settings not preserved")
	}
	if result.NextCheck == 0 || result.Interval != 1 || !result.Snapshot.Tasks[0].Claimed || !slices.Equal(campus.calls, []string{"password", "sms", "verified", "claim"}) {
		t.Fatal("manual sync should use the saved rules once and keep the timer")
	}
	payload, _ := json.Marshal(claim{"wifi", result.Snapshot.Tasks[0].Period})
	raw = call("POST", path+"/claim", string(payload), 200)
	if !campus.claimed || !strings.Contains(raw, `"claimed":true`) || len(campus.calls) != 4 {
		t.Fatal("an already claimed task must not be resubmitted")
	}
	call("POST", path+"/forget", "{}", 200)
	raw = call("POST", path+"/login", `{"password":"test-only","remember":true}`, 200)
	if !strings.Contains(raw, `"has_password":true`) {
		t.Fatal("login update lost password")
	}
	call("DELETE", path, "{}", 200)
	handler = start()
	if strings.TrimSpace(call("GET", "/api/accounts", "", 200)) != "[]" {
		t.Fatal("deleted record reappeared")
	}
}

func TestManualInitialGrantAPI(t *testing.T) {
	h, id, p := startScheduleTest(t, defaults())
	p.initialHTML, p.afterClaim = fullSeat+initialOffer, "600"
	handler := h.handler()
	post := func(action, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/accounts/"+id+"/"+action, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Qoder-UI", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), "initial-token") {
			t.Fatalf("unexpected response to %s: %d", action, w.Code)
		}
		return w.Body.String()
	}
	post("claim", `{"task":"","period":"once"}`, 422)
	post("claim-initial", `{"task":"checkin"}`, 422)
	p.expect(t)
	if !strings.Contains(post("sync", "{}", 200), `"initial":{"amount":2000,"can_claim":true`) {
		t.Fatal("initial grant missing from the snapshot")
	}
	p.expect(t, "read")
	if strings.Contains(post("claim-initial", "{}", 200), `"initial":`) {
		t.Fatal("the initial grant should disappear after the portal unlocks")
	}
	p.expect(t, "read", initialKey, "refresh")
}

func TestIntervalInput(t *testing.T) {
	for _, interval := range []int{-1, 0, 1, 2, 4, 5, 15, 1440, 1441} {
		for _, action := range []string{"add", "settings"} {
			body := map[string]any{"interval": interval}
			if action == "add" {
				body["username"], body["password"] = "demo01", "test-only"
			}
			data, _ := json.Marshal(body)
			c, ok := parseCommand(action, "", data)
			if ok != (interval >= 1 && interval <= 1440) {
				t.Fatalf("%s validation failed for interval %d", action, interval)
			}
			if !ok {
				continue
			}
			s := c.settings
			if c.create != nil {
				s = c.create.Settings
			}
			if s.Interval != interval {
				t.Fatalf("%s changed interval %d to %d", action, interval, s.Interval)
			}
		}
	}
}

func TestEncryptedFilesRejectWrongKeyAndTampering(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "")
	dir := t.TempDir()
	v, _, err := openVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := newAccount("EXAMPLE", defaults())
	if err = v.save(a); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENCRYPTION_KEY", base64.URLEncoding.EncodeToString(make([]byte, 32)))
	if _, _, err = openVault(dir); err == nil {
		t.Fatal("accepted wrong key")
	}
	t.Setenv("ENCRYPTION_KEY", "")
	file := filepath.Join(dir, a.ID+".account")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err = os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = openVault(dir); err == nil {
		t.Fatal("accepted modified account")
	}
	if err = os.Remove(filepath.Join(dir, "vault.key")); err != nil {
		t.Fatal(err)
	}
	if _, _, err = openVault(dir); err == nil {
		t.Fatal("regenerated missing key despite existing files")
	}
}

func TestRejectForeignOrigin(t *testing.T) {
	handler := newHelper(nil, nil).handler()
	for _, origin := range []string{"", "https://other.invalid"} {
		req := httptest.NewRequest("POST", "http://helper/api/accounts", strings.NewReader("{}"))
		if origin != "" {
			req.Header.Set("Origin", origin)
			req.Header.Set("X-Qoder-UI", "1")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal("unsafe operation accepted")
		}
	}
}
