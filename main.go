package main

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

//go:embed helper/static/*
var assets embed.FS

const listenAddr = ":52426"

var usernamePattern = regexp.MustCompile("^[A-Za-z0-9._-]{3,64}$")
var pinPattern = regexp.MustCompile("^[0-9]{4,10}$")

func reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}

func (h *helper) list(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	items := make([]*record, 0, len(h.records))
	for _, r := range h.records {
		items = append(items, r)
	}
	slices.SortFunc(items, func(x, y *record) int { return cmp.Compare(x.account.CreatedAt, y.account.CreatedAt) })
	views := make([]view, 0, len(items))
	for _, r := range items {
		views = append(views, r.view())
	}
	h.mu.Unlock()
	reply(w, 200, views)
}

func decode(data []byte, dest any) bool {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(dest) == nil && dec.Decode(new(any)) == io.EOF
}

func (s Settings) valid() bool {
	return s.Threshold >= 0 && s.Threshold <= 100 && s.Interval >= 1 && s.Interval <= 1440 && utf8.RuneCountInString(s.Label) <= 32
}
func (c credentials) valid() bool {
	return c.Password != "" && utf8.RuneCountInString(c.Password) <= 256
}

func parseCommand(action, id string, data []byte) (command, bool) {
	c := command{action: action, id: id, settings: defaults(), credentials: credentials{Remember: true}}
	switch action {
	case "add":
		body := struct {
			Username string `json:"username"`
			Settings
			credentials
		}{Settings: defaults(), credentials: c.credentials}
		if !decode(data, &body) || !body.Settings.valid() || !body.credentials.valid() || !usernamePattern.MatchString(body.Username) {
			return c, false
		}
		c.create = newAccount(strings.ToUpper(body.Username), body.Settings)
		c.id = c.create.ID
		c.credentials = body.credentials
	case "login":
		if !decode(data, &c.credentials) || !c.credentials.valid() {
			return c, false
		}
	case "verify":
		if !decode(data, &c.verification) || !pinPattern.MatchString(c.Pin) {
			return c, false
		}
	case "settings":
		if !decode(data, &c.settings) || !c.settings.valid() {
			return c, false
		}
	case "claim":
		if !decode(data, &c.claim) || !boardID.MatchString(c.Task) || len(c.Period) == 0 || len(c.Period) > 64 {
			return c, false
		}
	case "forget", "delete", "sms", "sync", "claim-initial":
		if !decode(data, &struct{}{}) {
			return c, false
		}
	default:
		return c, false
	}
	return c, true
}

func (h *helper) mutate(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if r.Header.Get("X-Qoder-UI") != "1" || origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host {
			fail(w, 403, "请从同一站点操作")
			return
		}
		if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
			fail(w, 415, "仅支持 JSON")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		if err != nil {
			fail(w, 413, "请求大小不符合限制")
			return
		}
		c, ok := parseCommand(action, r.PathValue("id"), data)
		if !ok {
			fail(w, 422, "输入不合法，请检查各字段的格式和范围")
			return
		}
		result, err := h.execute(c)
		switch {
		case errors.Is(err, errMissing):
			fail(w, 404, err.Error())
		case err != nil:
			if _, ok := err.(userError); ok {
				fail(w, 409, err.Error())
				return
			}
			fail(w, 500, "无法保存数据，请检查目录权限和剩余空间")
		case action == "delete":
			reply(w, 200, map[string]bool{"ok": true})
		default:
			reply(w, 200, result)
		}
	}
}

func (h *helper) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("GET /api/accounts", h.list)
	mux.HandleFunc("POST /api/accounts", h.mutate("add"))
	mux.HandleFunc("PUT /api/accounts/{id}", h.mutate("settings"))
	mux.HandleFunc("DELETE /api/accounts/{id}", h.mutate("delete"))
	for _, action := range []string{"login", "forget", "sync", "verify", "sms", "claim", "claim-initial"} {
		mux.HandleFunc("POST /api/accounts/{id}/"+action, h.mutate(action))
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, assets, "helper/static/index.html")
	})
	mux.HandleFunc("GET /static/{file}", func(w http.ResponseWriter, r *http.Request) {
		f := r.PathValue("file")
		if strings.ContainsAny(f, "/\\") || strings.HasPrefix(f, ".") {
			http.NotFound(w, r)
			return
		}
		http.ServeFileFS(w, r, assets, "helper/static/"+f)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'; connect-src 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		mux.ServeHTTP(w, r)
	})
}

func probe() error {
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{}}
	r, err := client.Get("http://127.0.0.1" + listenAddr + "/healthz")
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("health: %d", r.StatusCode)
	}
	return nil
}

func serve() error {
	dir := cmp.Or(os.Getenv("DATA_DIR"), "data")
	if err := initData(dir); err != nil {
		return err
	}
	db, accounts, err := openVault(dir)
	if err != nil {
		return err
	}
	h := newHelper(db, accounts)
	server := http.Server{Addr: listenAddr, Handler: h.handler(), ReadTimeout: 15 * time.Second, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32768}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				h.tick()
			}
		}
	}()
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	log.Print("USTC Qoder Helper HTTP " + listenAddr)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 20*time.Second)
		defer stop()
		err := server.Shutdown(shutdown)
		select {
		case <-stopped:
		case <-shutdown.Done():
		}
		return err
	}
}

func main() {
	if len(os.Args) > 1 {
		if len(os.Args) != 2 || os.Args[1] != "health" {
			log.Fatal("usage: ustc-qoder-helper [health]")
		}
		if err := probe(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := serve(); err != nil {
		log.Fatal(err)
	}
}
