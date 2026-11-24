package main

import (
	"testing"
	"time"
)

func TestHeartbeatOffsetSpreadsAcrossWindow(t *testing.T) {
	for _, tc := range []struct {
		index, fleet int
		window, want time.Duration
	}{
		{0, 4000, 60 * time.Second, 0},
		{2000, 4000, 60 * time.Second, 30 * time.Second},
		{3999, 4000, 60 * time.Second, 59985 * time.Millisecond},
		{5, 10, 0, 0},
	} {
		if got := heartbeatOffset(tc.index, tc.fleet, tc.window); got != tc.want {
			t.Errorf("offset(%d,%d,%s)=%s, want %s", tc.index, tc.fleet, tc.window, got, tc.want)
		}
	}
}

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
