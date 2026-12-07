package sources

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// TikTokBrowser searches TikTok by driving a real Chrome on this machine and
// reading the JSON that tiktok.com itself loads. The browser computes TikTok's
// tokens and request signatures, so nothing has to be reverse engineered, and
// a persistent profile keeps cookies between runs so TikTok sees a returning
// visitor. It needs a residential (home) IP: datacenter IPs get blocked.
type TikTokBrowser struct {
	ChromePath string        // empty: find Chrome automatically
	ProfileDir string        // persistent Chrome profile
	Headless   bool          // false shows the window, e.g. to solve a captcha
	BaseURL    string        // https://www.tiktok.com (tests point it elsewhere)
	Timeout    time.Duration // whole search
	Idle       time.Duration // stop after this long without new posts
	// WaitForHuman is how long a captcha or login wall stays open for you to
	// solve in the window before the search gives up (0: fail at once).
	WaitForHuman time.Duration
	mu           sync.Mutex // a Chrome profile can be used by one browser at a time
}

func NewTikTokBrowser(chromePath, profileDir string, headless bool) *TikTokBrowser {
	t := &TikTokBrowser{ChromePath: chromePath, ProfileDir: profileDir, Headless: headless,
		BaseURL: "https://www.tiktok.com", Timeout: 90 * time.Second, Idle: 12 * time.Second}
	if !headless {
		t.WaitForHuman = 5 * time.Minute // nobody can solve a captcha in a hidden window
	}
	return t
}

const blockedJS = `!!document.querySelector('[id*="captcha"], [class*="captcha"], [class*="LoginContainer"]')`

func (t *TikTokBrowser) Platform() string { return "tiktok" }

// ErrBlocked means TikTok showed a captcha or login wall instead of results.
var ErrBlocked = errors.New("tiktok: blocked by captcha or login wall")

func (t *TikTokBrowser) searchURL(query string) string {
	if tag, ok := strings.CutPrefix(query, "#"); ok {
		return t.BaseURL + "/tag/" + url.PathEscape(tag)
	}
	return t.BaseURL + "/search/video?q=" + url.QueryEscape(query)
}

// isFeedResponse reports whether a response from the page carries posts.
func isFeedResponse(u string) bool {
	for _, p := range []string{"/api/challenge/item_list", "/api/search/item", "/api/search/general", "/api/search/video", "/api/recommend/item_list"} {
		if strings.Contains(u, p) {
			return true
		}
	}
	return false
}

func (t *TikTokBrowser) Search(ctx context.Context, query string, limit int) ([]db.Item, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	query = strings.TrimSpace(query)

	if t.ProfileDir != "" {
		if err := os.MkdirAll(t.ProfileDir, 0o700); err != nil {
			return nil, err
		}
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", t.Headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("enable-automation", false),
		chromedp.WindowSize(1280, 900),
	)
	if t.ProfileDir != "" {
		opts = append(opts, chromedp.UserDataDir(t.ProfileDir))
	}
	if t.ChromePath != "" {
		opts = append(opts, chromedp.ExecPath(t.ChromePath))
	}
	if os.Getuid() == 0 || os.Getenv("CI") != "" {
		opts = append(opts, chromedp.NoSandbox) // containers and CI runners cannot use Chrome's sandbox
	}
	ctx, cancel := context.WithTimeout(ctx, t.Timeout+t.WaitForHuman)
	defer cancel()
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	bctx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	var (
		mu      sync.Mutex
		items   []db.Item
		seen    = map[string]bool{}
		pending = map[network.RequestID]bool{}
		grew    = make(chan struct{}, 1)
	)
	collect := func(body []byte) {
		mu.Lock()
		defer mu.Unlock()
		got, err := parseTikTokWeb(body, seen)
		if err != nil || len(got) == 0 {
			return
		}
		items = append(items, got...)
		select {
		case grew <- struct{}{}:
		default:
		}
	}
	// Listen must not run commands, so finished feed responses are handed to
	// a goroutine that fetches their bodies.
	ready := make(chan network.RequestID, 256)
	err := chromedp.Listen(bctx, func(ev any) {
		switch e := ev.(type) {
		case *network.EventResponseReceived:
			if e.Response != nil && isFeedResponse(e.Response.URL) {
				mu.Lock()
				pending[e.RequestID] = true
				mu.Unlock()
			}
		case *network.EventLoadingFinished:
			mu.Lock()
			ok := pending[e.RequestID]
			delete(pending, e.RequestID)
			mu.Unlock()
			if ok {
				select {
				case ready <- e.RequestID:
				default:
				}
			}
		}
	})
	if err != nil {
		return nil, fmt.Errorf("tiktok browser: %w (is Chrome installed? set CHROME_PATH)", err)
	}
	go func() {
		for {
			select {
			case <-bctx.Done():
				return
			case id := <-ready:
				res, err := chromedp.Call(bctx, network.GetResponseBody, network.GetResponseBodyParams{RequestID: id})
				if err == nil {
					collect(res.Body)
				}
			}
		}
	}()

	if _, err := chromedp.Call(bctx, network.Enable, network.EnableParams{}); err != nil {
		return nil, fmt.Errorf("tiktok browser: %w", err)
	}
	if t.Headless {
		if err := hideHeadless(bctx); err != nil {
			return nil, fmt.Errorf("tiktok browser: %w", err)
		}
	}
	solved := false
	for {
		blocked, err := t.load(bctx, ctx, query, limit, &mu, &items, collect, grew)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		n := len(items)
		mu.Unlock()
		if n > 0 {
			break
		}
		if !blocked {
			log.Printf("tiktok browser: no posts for %q", query)
			break
		}
		if t.WaitForHuman <= 0 {
			return nil, fmt.Errorf("%w: set TIKTOK_BROWSER_HEADLESS=false, press Sync, then solve it (or log in) in the Chrome window; the profile remembers it", ErrBlocked)
		}
		if solved || !t.waitUntilSolved(bctx) {
			return nil, fmt.Errorf("%w: not solved within %s; press Sync and solve it in the Chrome window", ErrBlocked, t.WaitForHuman)
		}
		solved = true // reload the search once, now with the solved session
	}
	mu.Lock()
	defer mu.Unlock()
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

// load opens the search page and scrolls until limit posts, a quiet spell or
// the deadline. It stops early and reports blocked when a captcha or login
// wall shows up before any post.
func (t *TikTokBrowser) load(bctx, ctx context.Context, query string, limit int, mu *sync.Mutex, items *[]db.Item, collect func([]byte), grew chan struct{}) (blocked bool, err error) {
	if err := chromedp.Do(bctx, chromedp.Navigate(t.searchURL(query))); err != nil {
		return false, fmt.Errorf("tiktok browser: open %s: %w", t.searchURL(query), err)
	}
	// posts embedded in the first HTML (rehydration data)
	embedded, _ := chromedp.Run(bctx, chromedp.Evaluate[string](`(() => {
		const el = document.getElementById("__UNIVERSAL_DATA_FOR_REHYDRATION__") || document.getElementById("SIGI_STATE");
		return el ? el.textContent : "";
	})()`))
	if embedded != "" {
		collect([]byte(embedded))
	}
	idle := time.NewTimer(t.Idle)
	defer idle.Stop()
	for {
		mu.Lock()
		n := len(*items)
		mu.Unlock()
		if n >= limit {
			return false, nil
		}
		if n == 0 {
			if b, _ := chromedp.Run(bctx, chromedp.Evaluate[bool](blockedJS)); b {
				return true, nil
			}
		}
		// scroll like a person: a screen at a time with uneven pauses
		_, _ = chromedp.Run(bctx, chromedp.Evaluate[bool](`(window.scrollBy(0, window.innerHeight * (0.8 + Math.random() * 0.6)), true)`))
		select {
		case <-grew:
			idle.Reset(t.Idle)
		case <-idle.C:
			return false, nil
		case <-ctx.Done():
			return false, nil
		case <-time.After(time.Duration(900+rand.IntN(1200)) * time.Millisecond):
		}
	}
}

// waitUntilSolved keeps the window open while someone solves the captcha or
// logs in, and reports whether the wall went away in time.
func (t *TikTokBrowser) waitUntilSolved(bctx context.Context) bool {
	log.Printf("tiktok browser: captcha or login wall; solve it in the Chrome window (waiting up to %s)", t.WaitForHuman)
	deadline := time.After(t.WaitForHuman)
	for {
		select {
		case <-bctx.Done():
			return false
		case <-deadline:
			return false
		case <-time.After(2 * time.Second):
		}
		blocked, err := chromedp.Run(bctx, chromedp.Evaluate[bool](blockedJS))
		if err == nil && !blocked {
			log.Printf("tiktok browser: wall gone, searching again")
			return true
		}
	}
}

// hideHeadless removes "HeadlessChrome" from the user agent and client hints.
// A hidden Chrome announces itself with it, and TikTok's bot protection
// answers that with "Access Denied" (HTTP 403).
func hideHeadless(bctx context.Context) error {
	type brand struct{ Brand, Version string }
	type info struct {
		UA       string
		Platform string
		Mobile   bool
		Brands   []brand
	}
	in, err := chromedp.Run(bctx, chromedp.Evaluate[info](`(() => {
		const d = navigator.userAgentData || {brands: [], platform: "", mobile: false};
		return {UA: navigator.userAgent, Platform: d.platform, Mobile: d.mobile,
			Brands: d.brands.map(b => ({Brand: b.brand, Version: b.version}))};
	})()`))
	if err != nil {
		return err
	}
	meta := &emulation.UserAgentMetadata{Platform: in.Platform, Mobile: in.Mobile}
	for _, b := range in.Brands {
		name := b.Brand
		if name == "HeadlessChrome" {
			name = "Google Chrome"
		}
		meta.Brands = append(meta.Brands, &emulation.UserAgentBrandVersion{Brand: name, Version: b.Version})
	}
	_, err = chromedp.Call(bctx, emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{
		UserAgent:         strings.ReplaceAll(in.UA, "HeadlessChrome", "Chrome"),
		AcceptLanguage:    "th-TH,th;q=0.9,en-US;q=0.8,en;q=0.7",
		UserAgentMetadata: meta,
	})
	return err
}
