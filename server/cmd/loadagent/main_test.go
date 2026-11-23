package main

import (
	"testing"
	"time"
)

func TestP95NearestRank(t *testing.T) {
	samples := make([]time.Duration, 20)
	for i := range samples {
		samples[i] = time.Duration(20-i) * time.Millisecond
	}
	if got := p95(samples); got != 19*time.Millisecond {
		t.Fatalf("p95=%s", got)
	}
	if got := p95(nil); got != 0 {
		t.Fatalf("empty p95=%s", got)
	}
}

func TestLabOrigin(t *testing.T) {
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"https://127.0.0.1:8443", true}, {"https://[::1]:8443", true},
		{"https://localhost:8443", false}, {"https://192.0.2.1:8443", false},
		{"http://127.0.0.1:8443", false}, {"https://127.0.0.1:8443/a", false},
		{"https://user@127.0.0.1:8443", false},
	} {
		if got := labOrigin(tc.url) == nil; got != tc.ok {
			t.Errorf("%s accepted=%v", tc.url, got)
		}
	}
}
