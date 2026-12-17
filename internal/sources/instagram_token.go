package sources

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Token states shown in the UI.
const (
	TokenOK      = "ok"      // valid and not close to expiring
	TokenWarn    = "warn"    // valid but expires within WarnDays
	TokenExpired = "expired" // past its expiry or rejected by Meta (code 190)
	TokenUnknown = "unknown" // not checked yet or the check failed
)

// tokenRefreshDays: with an app id and secret, a token with fewer days left
// than this is exchanged for a new ~60-day one.
const tokenRefreshDays = 20

// TokenStatus is what the UI shows about INSTAGRAM_TOKEN.
type TokenStatus struct {
	State     string     `json:"state"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"` // nil: never expires
	// DataAccessExpiresAt is Meta's 90-day data access window; only logging in
	// again (a new token from Graph API Explorer) extends it.
	DataAccessExpiresAt *time.Time `json:"data_access_expires_at,omitempty"`
	DaysLeft            *int       `json:"days_left,omitempty"` // to the earlier of the two
	AutoRefresh         bool       `json:"auto_refresh"`
	RefreshedAt         *time.Time `json:"refreshed_at,omitempty"`
	CheckedAt           *time.Time `json:"checked_at,omitempty"`
	Message             string     `json:"message,omitempty"`
}

// InstagramTokens keeps INSTAGRAM_TOKEN alive: it reads the expiry with
// debug_token, warns WarnDays ahead and, when AppID and AppSecret are set,
// swaps the token for a new long-lived one (fb_exchange_token) before it
// expires. A refreshed token is kept in File (mode 0600), because .env is
// never rewritten; putting a different token in .env wins over the file.
type InstagramTokens struct {
	BaseURL   string // https://graph.facebook.com/v22.0
	AppID     string
	AppSecret string
	File      string
	WarnDays  int
	Client    *http.Client
	Now       func() time.Time

	mu     sync.Mutex
	token  string
	source string // sha256 of the .env token the current one came from
	status TokenStatus
}

type savedToken struct {
	Source      string    `json:"source_sha256"`
	Token       string    `json:"token"`
	RefreshedAt time.Time `json:"refreshed_at"`
}

func NewInstagramTokens(envToken, version, appID, appSecret, file string, warnDays int) *InstagramTokens {
	t := &InstagramTokens{BaseURL: "https://graph.facebook.com/" + version, AppID: appID, AppSecret: appSecret,
		File: file, WarnDays: warnDays, Client: &http.Client{Timeout: 30 * time.Second}, Now: time.Now}
	t.token, t.source = envToken, hash(envToken)
	t.status = TokenStatus{State: TokenUnknown, AutoRefresh: t.canRefresh(), Message: "ยังไม่ได้ตรวจ token"}
	if b, err := os.ReadFile(file); err == nil {
		var s savedToken
		if json.Unmarshal(b, &s) == nil && s.Source == t.source && s.Token != "" {
			t.token = s.Token
			ra := s.RefreshedAt
			t.status.RefreshedAt = &ra
		}
	}
	return t
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (t *InstagramTokens) canRefresh() bool { return t.AppID != "" && t.AppSecret != "" }

// Token is the token to call the API with.
func (t *InstagramTokens) Token() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.token
}

func (t *InstagramTokens) Status() TokenStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

// MarkExpired records that Meta rejected the token during a sync.
func (t *InstagramTokens) MarkExpired(msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Now()
	t.status.State, t.status.CheckedAt = TokenExpired, &now
	t.status.Message = "Meta ปฏิเสธ token: " + msg + " ต้องสร้าง INSTAGRAM_TOKEN ใหม่ใส่ .env แล้วรีสตาร์ท"
}

// Run checks now and then every interval until ctx ends.
func (t *InstagramTokens) Run(ctx context.Context, interval time.Duration) {
	for {
		if err := t.Check(ctx); err != nil && ctx.Err() == nil {
			log.Printf("instagram token: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Check reads the token's expiry, refreshes it when due, and updates Status.
func (t *InstagramTokens) Check(ctx context.Context) error {
	tok := t.Token()
	info, err := t.debug(ctx, tok)
	if err != nil {
		t.setUnknown("ตรวจ token ไม่สำเร็จ: " + err.Error())
		return err
	}
	if info.valid && t.canRefresh() && info.expires != nil && info.expires.Sub(t.Now()) < tokenRefreshDays*24*time.Hour {
		if newTok, err := t.exchange(ctx, tok); err != nil {
			log.Printf("instagram token: refresh failed: %v", err)
		} else if newInfo, err := t.debug(ctx, newTok); err == nil && newInfo.valid {
			if err := t.save(newTok); err != nil {
				log.Printf("instagram token: %v", err)
			}
			tok, info = newTok, newInfo
			log.Printf("instagram token: refreshed, now expires %s", fmtExpiry(info.expires))
		}
	}
	t.setStatus(tok, info)
	return nil
}

func fmtExpiry(at *time.Time) string {
	if at == nil {
		return "never"
	}
	return at.Format("2006-01-02")
}

type tokenInfo struct {
	valid      bool
	expires    *time.Time
	dataAccess *time.Time
	reason     string
}

func (t *InstagramTokens) setUnknown(msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Now()
	t.status.State, t.status.Message, t.status.CheckedAt = TokenUnknown, msg, &now
}

func (t *InstagramTokens) setStatus(tok string, info tokenInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Now()
	if tok != t.token {
		t.token = tok
		t.status.RefreshedAt = &now
	}
	s := TokenStatus{ExpiresAt: info.expires, DataAccessExpiresAt: info.dataAccess, AutoRefresh: t.canRefresh(),
		RefreshedAt: t.status.RefreshedAt, CheckedAt: &now}
	end := info.expires
	if info.dataAccess != nil && (end == nil || info.dataAccess.Before(*end)) {
		end = info.dataAccess
	}
	if end != nil {
		d := int(end.Sub(now).Hours() / 24)
		s.DaysLeft = &d
	}
	switch {
	case !info.valid || (end != nil && !end.After(now)):
		s.State = TokenExpired
		s.Message = "INSTAGRAM_TOKEN หมดอายุหรือใช้ไม่ได้แล้ว Instagram จะ sync ไม่ได้ ต้องสร้าง token ใหม่ใส่ .env แล้วรีสตาร์ท"
		if info.reason != "" {
			s.Message += " (" + info.reason + ")"
		}
	case end != nil && end.Sub(now) < time.Duration(t.WarnDays)*24*time.Hour:
		s.State = TokenWarn
		if end == info.dataAccess {
			s.Message = fmt.Sprintf("สิทธิ์เข้าถึงข้อมูลของ INSTAGRAM_TOKEN จะหมดในอีก %d วัน (%s) ต่ออายุอัตโนมัติไม่ได้ ต้องสร้าง token ใหม่ใน Graph API Explorer", *s.DaysLeft, end.Local().Format("2 Jan 2006"))
		} else {
			s.Message = fmt.Sprintf("INSTAGRAM_TOKEN จะหมดอายุในอีก %d วัน (%s)", *s.DaysLeft, end.Local().Format("2 Jan 2006"))
			if t.canRefresh() {
				s.Message += " และต่ออายุอัตโนมัติไม่สำเร็จ ดู log ของแอป หรือสร้าง token ใหม่"
			} else {
				s.Message += " ตั้ง INSTAGRAM_APP_ID และ INSTAGRAM_APP_SECRET ใน .env ให้แอปต่ออายุเอง หรือสร้าง token ใหม่"
			}
		}
	default:
		s.State = TokenOK
	}
	t.status = s
}

// debug reads the token's expiry. It authenticates with the app token when
// there is one, else with the token itself.
func (t *InstagramTokens) debug(ctx context.Context, tok string) (tokenInfo, error) {
	auth := tok
	if t.canRefresh() {
		auth = t.AppID + "|" + t.AppSecret
	}
	var res struct {
		Data struct {
			IsValid             bool  `json:"is_valid"`
			ExpiresAt           int64 `json:"expires_at"`
			DataAccessExpiresAt int64 `json:"data_access_expires_at"`
			Error               struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"data"`
	}
	q := url.Values{"input_token": {tok}}
	if err := t.call(ctx, t.BaseURL+"/debug_token?"+q.Encode(), auth, &res); err != nil {
		return tokenInfo{}, err
	}
	info := tokenInfo{valid: res.Data.IsValid, reason: res.Data.Error.Message}
	if res.Data.ExpiresAt > 0 { // 0 means it never expires (e.g. a Page token)
		e := time.Unix(res.Data.ExpiresAt, 0).UTC()
		info.expires = &e
	}
	if res.Data.DataAccessExpiresAt > 0 {
		d := time.Unix(res.Data.DataAccessExpiresAt, 0).UTC()
		info.dataAccess = &d
	}
	return info, nil
}

// exchange swaps a valid long-lived token for a new one. Meta needs the app
// secret and token in the query string; the URL is never logged.
func (t *InstagramTokens) exchange(ctx context.Context, tok string) (string, error) {
	q := url.Values{"grant_type": {"fb_exchange_token"}, "client_id": {t.AppID},
		"client_secret": {t.AppSecret}, "fb_exchange_token": {tok}}
	var res struct {
		AccessToken string `json:"access_token"`
	}
	if err := t.call(ctx, t.BaseURL+"/oauth/access_token?"+q.Encode(), "", &res); err != nil {
		return "", err
	}
	if res.AccessToken == "" {
		return "", errors.New("no access_token in the reply")
	}
	return res.AccessToken, nil
}

func (t *InstagramTokens) call(ctx context.Context, u, auth string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return errors.New("bad request")
	}
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	resp, err := t.Client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // drop the URL: it holds the token and app secret
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(body, &e)
		if e.Error.Message == "" {
			e.Error.Message = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, e.Error.Message)
	}
	return json.Unmarshal(body, out)
}

func (t *InstagramTokens) save(tok string) error {
	b, _ := json.Marshal(savedToken{Source: t.source, Token: tok, RefreshedAt: t.Now().UTC()})
	if err := os.MkdirAll(filepath.Dir(t.File), 0o700); err != nil {
		return err
	}
	tmp := t.File + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.File)
}
