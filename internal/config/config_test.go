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
