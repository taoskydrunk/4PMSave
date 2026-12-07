package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const apifyBase = "https://api.apify.com/v2"

// ErrNoToken means APIFY_TOKEN is not configured.
var ErrNoToken = errors.New("APIFY_TOKEN is not set: add it to .env")

// Apify runs an actor synchronously and returns its dataset items as raw JSON.
type Apify struct {
	Token   string
	BaseURL string
	Client  *http.Client
}

func NewApify(token string) Apify {
	return Apify{Token: token, BaseURL: apifyBase, Client: &http.Client{Timeout: 5 * time.Minute}}
}

func (a Apify) Run(ctx context.Context, actor string, input any, limit int) ([]byte, error) {
	if a.Token == "" {
		return nil, ErrNoToken
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/acts/%s/run-sync-get-dataset-items?format=json&limit=%d", a.BaseURL, url.PathEscape(actor), limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.Token)
	resp, err := a.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("apify: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 50<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("apify %s: HTTP %d: %s", actor, resp.StatusCode, truncate(string(raw), 300))
	}
	return raw, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
