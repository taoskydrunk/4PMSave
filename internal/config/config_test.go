package config

import "testing"

func TestIsLoopback(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1:8080": true, "localhost:1": true, "[::1]:80": true, "0.0.0.0:8080": false, ":8080": false} {
		if got := IsLoopback(addr); got != want {
			t.Errorf("%s: got %v", addr, got)
		}
	}
}

func TestApifySwitch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c, err := Load()
	if err != nil || !c.ApifyEnabled {
		t.Fatalf("default on: %v %v", c.ApifyEnabled, err)
	}
	t.Setenv("APIFY_ENABLED", "false")
	if c, err = Load(); err != nil || c.ApifyEnabled {
		t.Fatalf("off: %v %v", c.ApifyEnabled, err)
	}
	t.Setenv("TIKTOK_SOURCE", "apify")
	if _, err = Load(); err == nil {
		t.Fatal("TIKTOK_SOURCE=apify with Apify off must fail")
	}
}

func TestPlatformSwitches(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c, err := Load()
	if err != nil || c.TikTokEnabled || c.FacebookEnabled {
		t.Fatalf("defaults: both off: %v %v %v", c.TikTokEnabled, c.FacebookEnabled, err)
	}
	t.Setenv("TIKTOK_ENABLED", "true")
	t.Setenv("FACEBOOK_ENABLED", "true")
	if c, err = Load(); err != nil || !c.TikTokEnabled || !c.FacebookEnabled {
		t.Fatalf("switched: %v %v %v", c.TikTokEnabled, c.FacebookEnabled, err)
	}
	t.Setenv("FACEBOOK_ENABLED", "maybe")
	if _, err = Load(); err == nil {
		t.Fatal("bad value must fail")
	}
}

func TestInstagramConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c, err := Load()
	if err != nil || c.InstagramEnabled || c.InstagramVersion != "v22.0" || c.InstagramMedia != "recent" || c.InstagramMaxPages != 10 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	t.Setenv("INSTAGRAM_ENABLED", "true")
	t.Setenv("INSTAGRAM_TOKEN", "t")
	t.Setenv("INSTAGRAM_USER_ID", "1")
	if c, err = Load(); err != nil || !c.InstagramEnabled || c.InstagramToken != "t" || c.InstagramUserID != "1" {
		t.Fatalf("set: %+v %v", c, err)
	}
	t.Setenv("INSTAGRAM_MEDIA", "both")
	t.Setenv("INSTAGRAM_MAX_PAGES", "3")
	if c, err = Load(); err != nil || c.InstagramMedia != "both" || c.InstagramMaxPages != 3 {
		t.Fatalf("media/pages: %+v %v", c, err)
	}
	for k, v := range map[string]string{"INSTAGRAM_MEDIA": "popular", "INSTAGRAM_MAX_PAGES": "0"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := Load(); err == nil {
				t.Errorf("%s=%s must fail", k, v)
			}
		})
	}
}
