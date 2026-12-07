package sources

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	"github.com/taoskydrunk/4pmsave/internal/db"
)

// Browser drives a real Chrome on this machine. A site's own page computes
// its tokens and request signatures, so nothing has to be reverse engineered,
// and a persistent profile keeps cookies and logins between runs, so the site
// sees a returning visitor. It needs a residential (home) IP: datacenter IPs
// get blocked. One Browser is shared by every source that uses the profile.
type Browser struct {
	ChromePath string        // empty: find Chrome automatically
	ProfileDir string        // persistent Chrome profile
	Headless   bool          // false shows the window, e.g. to solve a captcha or log in
	Timeout    time.Duration // whole search
	Idle       time.Duration // stop after this long without new posts
	// WaitForHuman is how long a captcha or login wall stays open for you to
	// solve in the window before the search gives up (0: fail at once).
	WaitForHuman time.Duration
	// DebugDir, when set, receives the raw responses of a search that found
	// nothing, to see what the site changed.
	DebugDir string
	mu       sync.Mutex // a Chrome profile can be used by one browser at a time
}

func NewBrowser(chromePath, profileDir string, headless bool) *Browser {
	b := &Browser{ChromePath: chromePath, ProfileDir: profileDir, Headless: headless,
		Timeout: 90 * time.Second, Idle: 12 * time.Second}
	if !headless {
		b.WaitForHuman = 5 * time.Minute // nobody can solve a captcha in a hidden window
	}
	return b
}

// ErrBlocked means the site showed a captcha or login wall instead of results.
var ErrBlocked = errors.New("blocked by captcha or login wall")

// page describes how to read one site's search results.
type page struct {
	name   string // for messages: tiktok, facebook
	url    string
	isFeed func(url string) bool // responses that carry posts
	parse  func(body []byte, seen map[string]bool) []db.Item
	// embeddedJS returns the JSON blobs embedded in the first HTML, as an array of strings.
	embeddedJS string
	blockedJS  string // true when a captcha or login wall is showing
	blockedFix string // what to do about it, shown in the error
}

func (b *Browser) scrape(ctx context.Context, p page, limit int) ([]db.Item, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.ProfileDir != "" {
		if err := os.MkdirAll(b.ProfileDir, 0o700); err != nil {
			return nil, err
		}
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", b.Headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("enable-automation", false),
		chromedp.WindowSize(1280, 900),
	)
	if b.ProfileDir != "" {
		opts = append(opts, chromedp.UserDataDir(b.ProfileDir))
	}
	if b.ChromePath != "" {
		opts = append(opts, chromedp.ExecPath(b.ChromePath))
	}
	if os.Getuid() == 0 || os.Getenv("CI") != "" {
		opts = append(opts, chromedp.NoSandbox) // containers and CI runners cannot use Chrome's sandbox
	}
	ctx, cancel := context.WithTimeout(ctx, b.Timeout+b.WaitForHuman)
	defer cancel()
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	bctx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	r := &run{p: p, seen: map[string]bool{}, grew: make(chan struct{}, 1)}
	// Listen must not run commands, so finished feed responses are handed to
	// a goroutine that fetches their bodies.
	pending := map[network.RequestID]bool{}
	ready := make(chan network.RequestID, 256)
	err := chromedp.Listen(bctx, func(ev any) {
		switch e := ev.(type) {
		case *network.EventResponseReceived:
			if e.Response != nil && p.isFeed(e.Response.URL) {
				r.mu.Lock()
				pending[e.RequestID] = true
				r.mu.Unlock()
			}
		case *network.EventLoadingFinished:
			r.mu.Lock()
			ok := pending[e.RequestID]
			delete(pending, e.RequestID)
			r.mu.Unlock()
			if ok {
				select {
				case ready <- e.RequestID:
				default:
				}
			}
		}
	})
	if err != nil {
		return nil, fmt.Errorf("%s browser: %w (is Chrome installed? set CHROME_PATH)", p.name, err)
	}
	go func() {
		for {
			select {
			case <-bctx.Done():
				return
			case id := <-ready:
				res, err := chromedp.Call(bctx, network.GetResponseBody, network.GetResponseBodyParams{RequestID: id})
				if err == nil {
					r.collect([]byte(res.Body))
				}
			}
		}
	}()

	if _, err := chromedp.Call(bctx, network.Enable, network.EnableParams{}); err != nil {
		return nil, fmt.Errorf("%s browser: %w", p.name, err)
	}
	if b.Headless {
		if err := hideHeadless(bctx); err != nil {
			return nil, fmt.Errorf("%s browser: %w", p.name, err)
		}
	}
	solved := false
	for {
		blocked, err := b.load(bctx, ctx, r, limit)
		if err != nil {
			return nil, err
		}
		if r.count() > 0 {
			break
		}
		if !blocked {
			log.Printf("%s browser: no posts at %s", p.name, p.url)
			b.dump(r)
			break
		}
		if b.WaitForHuman <= 0 {
			return nil, fmt.Errorf("%s: %w: %s", p.name, ErrBlocked, p.blockedFix)
		}
		if solved || !b.waitUntilSolved(bctx, p) {
			return nil, fmt.Errorf("%s: %w: not solved within %s; press Sync and solve it in the Chrome window", p.name, ErrBlocked, b.WaitForHuman)
		}
		solved = true // reload the search once, now with the solved session
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.items) > limit {
		r.items = r.items[:limit]
	}
	return r.items, nil
}

// run is the state of one search.
type run struct {
	p     page
	mu    sync.Mutex
	items []db.Item
	seen  map[string]bool
	raw   [][]byte // feed bodies, kept for a debug dump
	grew  chan struct{}
}

func (r *run) collect(body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.raw) < 20 {
		r.raw = append(r.raw, body)
	}
	got := r.p.parse(body, r.seen)
	if len(got) == 0 {
		return
	}
	r.items = append(r.items, got...)
	select {
	case r.grew <- struct{}{}:
	default:
	}
}

func (r *run) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.items)
}

// load opens the search page and scrolls until limit posts, a quiet spell or
// the deadline. It stops early and reports blocked when a captcha or login
// wall shows up before any post.
func (b *Browser) load(bctx, ctx context.Context, r *run, limit int) (blocked bool, err error) {
	if err := chromedp.Do(bctx, chromedp.Navigate(r.p.url)); err != nil {
		return false, fmt.Errorf("%s browser: open %s: %w", r.p.name, r.p.url, err)
	}
	if r.p.embeddedJS != "" {
		blobs, _ := chromedp.Run(bctx, chromedp.Evaluate[[]string](r.p.embeddedJS))
		for _, s := range blobs {
			r.collect([]byte(s))
		}
	}
	idle := time.NewTimer(b.Idle)
	defer idle.Stop()
	for {
		n := r.count()
		if n >= limit {
			return false, nil
		}
		if n == 0 {
			if blocked, _ := chromedp.Run(bctx, chromedp.Evaluate[bool](r.p.blockedJS)); blocked {
				return true, nil
			}
		}
		// scroll like a person: a screen at a time with uneven pauses
		_, _ = chromedp.Run(bctx, chromedp.Evaluate[bool](`(window.scrollBy(0, window.innerHeight * (0.8 + Math.random() * 0.6)), true)`))
		select {
		case <-r.grew:
			idle.Reset(b.Idle)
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
func (b *Browser) waitUntilSolved(bctx context.Context, p page) bool {
	log.Printf("%s browser: captcha or login wall; solve it (or log in) in the Chrome window (waiting up to %s)", p.name, b.WaitForHuman)
	deadline := time.After(b.WaitForHuman)
	for {
		select {
		case <-bctx.Done():
			return false
		case <-deadline:
			return false
		case <-time.After(2 * time.Second):
		}
		blocked, err := chromedp.Run(bctx, chromedp.Evaluate[bool](p.blockedJS))
		if err == nil && !blocked {
			log.Printf("%s browser: wall gone, searching again", p.name)
			return true
		}
	}
}

// dump saves what the site sent when nothing could be read from it.
func (b *Browser) dump(r *run) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if b.DebugDir == "" || len(r.raw) == 0 {
		return
	}
	dir := filepath.Join(b.DebugDir, fmt.Sprintf("%s-%s", r.p.name, time.Now().Format("20060102-150405")))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	for i, body := range r.raw {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("%02d.json", i)), body, 0o600)
	}
	log.Printf("%s browser: saved %d responses to %s for debugging", r.p.name, len(r.raw), dir)
}

// hideHeadless removes "HeadlessChrome" from the user agent and client hints.
// A hidden Chrome announces itself with it, and bot protection answers that
// with "Access Denied" (HTTP 403).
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
