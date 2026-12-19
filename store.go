package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Settings struct {
	Label       string  `json:"label"`
	Threshold   float64 `json:"threshold"`
	Interval    int     `json:"interval"`
	Enabled     bool    `json:"enabled"`
	FollowSite  bool    `json:"follow_site"`
	AutoDaily   bool    `json:"auto_daily"`
	AutoCheckin bool    `json:"auto_checkin"`
	AutoMonthly bool    `json:"auto_monthly"`
	AutoInvite  bool    `json:"auto_invite"`
}

func defaults() Settings {
	return Settings{Threshold: 85, Interval: 15, Enabled: true, FollowSite: true}
}

type Guard struct {
	Period, Category, State string
}

type Event struct {
	Time    int64  `json:"time"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// Only this subset of the account and a separately assessed board can reach the UI.
type Profile struct {
	Settings
	ID        string  `json:"id"`
	Username  string  `json:"username"`
	State     string  `json:"state"`
	Message   string  `json:"message"`
	CheckedAt int64   `json:"checked_at"`
	NextCheck int64   `json:"next_check"`
	Events    []Event `json:"events"`
}

type Account struct {
	Profile
	CreatedAt int64
	Password  string
	Storage   Storage
	Snapshot  *Board
	Guards    map[string]Guard
	Failures  int
}

func newAccount(user string, settings Settings) *Account {
	id := make([]byte, 12)
	rand.Read(id)
	return &Account{
		Profile:   Profile{Settings: settings, ID: hex.EncodeToString(id), Username: user, State: "new", Message: "等待首次登录", Events: []Event{}},
		CreatedAt: time.Now().UnixNano(), Guards: make(map[string]Guard),
	}
}

func (a *Account) log(kind, msg string) {
	a.Events = append([]Event{{time.Now().Unix(), kind, msg}}, a.Events[:min(99, len(a.Events))]...)
}

type vault struct {
	dir string
	cipher.AEAD
}

func openVault(dir string) (*vault, []*Account, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	var files []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".account") {
			files = append(files, entry.Name())
		}
	}
	keyText := os.Getenv("ENCRYPTION_KEY")
	if keyText == "" {
		path := filepath.Join(dir, "vault.key")
		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) && len(files) == 0 {
			key := make([]byte, 32)
			rand.Read(key)
			raw = []byte(base64.URLEncoding.EncodeToString(key))
			f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if e != nil {
				return nil, nil, e
			}
			_, err = f.Write(raw)
			err = errors.Join(err, f.Sync(), f.Close())
		}
		if err != nil {
			return nil, nil, fmt.Errorf("无法读取或创建 vault.key，请检查挂载目录与密钥: %w", err)
		}
		keyText = strings.TrimSpace(string(raw))
	}
	key, err := base64.URLEncoding.DecodeString(keyText)
	if err != nil || len(key) != 32 {
		return nil, nil, errors.New("密钥必须是 URL-safe Base64 格式的 32 字节数据")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, nil, err
	}
	v := &vault{dir, aead}
	var accounts []*Account
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, err
		}
		data, err = v.Open(nil, nil, data, []byte(name))
		a := new(Account)
		if err != nil || json.Unmarshal(data, a) != nil || len(a.ID) != 24 || a.ID+".account" != name || a.Guards == nil {
			return nil, nil, errors.New("无法解密账号数据，请检查密钥和文件完整性")
		}
		if a.State == "otp" || a.State == "new" {
			a.pause("服务已重启，请重新同步")
		}
		accounts = append(accounts, a)
	}
	return v, accounts, nil
}

// Write, sync and atomically replace an account before allowing any claim POST.
func (v *vault) save(a *Account) error {
	name := a.ID + ".account"
	plain, err := json.Marshal(a)
	if err != nil {
		return err
	}
	data := v.Seal(nil, nil, plain, []byte(name))
	f, err := os.CreateTemp(v.dir, ".save-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(v.dir, name)); err != nil {
		return err
	}
	return syncDir(v.dir)
}

func (v *vault) remove(id string) error {
	if err := os.Remove(filepath.Join(v.dir, id+".account")); err != nil {
		return err
	}
	return syncDir(v.dir)
}
