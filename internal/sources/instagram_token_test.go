package sources

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var tokNow = time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)

// fakeTokens serves debug_token and oauth/access_token. expiry maps a token
// to its expiry; a missing token is invalid.
func fakeTokens(t *testing.T, expiry map[string]time.Time, exchanges *int) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/v22.0/debug_token", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("access_token") != "" {
			t.Errorf("auth token must go in the header")
		}
		in := r.URL.Query().Get("input_token")
		exp, ok := expiry[in]
		if !ok {
			fmt.Fprint(w, `{"data":{"is_valid":false,"error":{"message":"Session has expired"}}}`)
			return
		}
		fmt.Fprintf(w, `{"data":{"is_valid":true,"expires_at":%d,"data_access_expires_at":%d}}`,
			exp.Unix(), tokNow.Add(80*24*time.Hour).Unix())
	})
	mux.HandleFunc("/v22.0/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("grant_type") != "fb_exchange_token" || q.Get("client_id") != "app" || q.Get("client_secret") != "secret" {
			t.Errorf("exchange query: %s", r.URL.RawQuery)
		}
		*exchanges++
		fmt.Fprint(w, `{"access_token":"new","token_type":"bearer","expires_in":5184000}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newTestTokens(srv *httptest.Server, env, appID, secret, file string) *InstagramTokens {
	tk := NewInstagramTokens(env, "v22.0", appID, secret, file, 7)
	tk.BaseURL = srv.URL + "/v22.0"
	tk.Now = func() time.Time { return tokNow }
	return tk
}

func TestInstagramTokenRefresh(t *testing.T) {
	var n int
	srv := fakeTokens(t, map[string]time.Time{"old": tokNow.Add(5 * 24 * time.Hour), "new": tokNow.Add(60 * 24 * time.Hour)}, &n)
	file := filepath.Join(t.TempDir(), "instagram-token.json")
	tk := newTestTokens(srv, "old", "app", "secret", file)
	if err := tk.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := tk.Status()
	if n != 1 || tk.Token() != "new" || st.State != TokenOK || *st.DaysLeft != 60 || st.RefreshedAt == nil || !st.AutoRefresh {
		t.Fatalf("after refresh: n=%d token=%s %+v", n, tk.Token(), st)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("saved file: %v %v", fi, err)
	}
	// after a restart with the same .env token, the refreshed one is used
	if got := newTestTokens(srv, "old", "app", "secret", file).Token(); got != "new" {
		t.Errorf("reload: %s", got)
	}
	// a different token in .env wins over the file
	if got := newTestTokens(srv, "other", "app", "secret", file).Token(); got != "other" {
		t.Errorf("new .env token: %s", got)
	}
	// far from expiry: no exchange
	if err := tk.Check(context.Background()); err != nil || n != 1 {
		t.Errorf("second check exchanged again: n=%d %v", n, err)
	}
}

func TestInstagramTokenWarnWithoutApp(t *testing.T) {
	var n int
	srv := fakeTokens(t, map[string]time.Time{"old": tokNow.Add(5*24*time.Hour + time.Hour)}, &n)
	tk := newTestTokens(srv, "old", "", "", filepath.Join(t.TempDir(), "t.json"))
	if err := tk.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := tk.Status()
	if n != 0 || st.State != TokenWarn || *st.DaysLeft != 5 || st.AutoRefresh || !strings.Contains(st.Message, "INSTAGRAM_APP_ID") {
		t.Fatalf("warn: n=%d %+v", n, st)
	}
}

func TestInstagramTokenExpired(t *testing.T) {
	var n int
	srv := fakeTokens(t, map[string]time.Time{}, &n)
	tk := newTestTokens(srv, "dead", "app", "secret", filepath.Join(t.TempDir(), "t.json"))
	if err := tk.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := tk.Status()
	if n != 0 || st.State != TokenExpired || !strings.Contains(st.Message, "Session has expired") {
		t.Fatalf("expired: n=%d %+v", n, st)
	}
}

func TestInstagramTokenNeverExpires(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"is_valid":true,"expires_at":0}}`)
	}))
	defer srv.Close()
	tk := newTestTokens(srv, "page", "", "", filepath.Join(t.TempDir(), "t.json"))
	tk.BaseURL = srv.URL
	if err := tk.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := tk.Status(); st.State != TokenOK || st.ExpiresAt != nil || st.DaysLeft != nil {
		t.Fatalf("never expires: %+v", st)
	}
}

func TestInstagramTokenCheckErrorHidesSecrets(t *testing.T) {
	tk := NewInstagramTokens("tok-secret", "v22.0", "app", "app-secret", filepath.Join(t.TempDir(), "t.json"), 7)
	tk.BaseURL = "http://127.0.0.1:1/v22.0" // nothing listens
	err := tk.Check(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error leaks the token or secret: %v", err)
	}
	if st := tk.Status(); st.State != TokenUnknown || strings.Contains(st.Message, "secret") {
		t.Fatalf("status: %+v", st)
	}
}

func TestInstagramGraphMarksTokenExpired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fresh" {
			t.Errorf("graph must use the managed token: %s", r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"Error validating access token","code":190}}`)
	}))
	defer srv.Close()
	tk := NewInstagramTokens("fresh", "v22.0", "", "", filepath.Join(t.TempDir(), "t.json"), 7)
	g := NewInstagramGraph("stale", "42", "v22.0")
	g.BaseURL, g.Tokens = srv.URL, tk
	if _, err := g.Search(context.Background(), "#cat", 5); err == nil {
		t.Fatal("want error")
	}
	if st := tk.Status(); st.State != TokenExpired {
		t.Fatalf("status: %+v", st)
	}
}
