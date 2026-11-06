package main

import (
	"runtime"
	"testing"
)

func TestExecuteMapsCommandsHonestly(t *testing.T) {
	// message: acked succeeded and logged; no secret or prompt in the ack.
	if r, _ := execute("message", map[string]any{"text": "hi"}); r != "succeeded" {
		t.Fatalf("message = %q, want succeeded", r)
	}
	// An unknown command is acked failed with a reason, never executed half-way.
	if r, reason := execute("load_and_wipe", nil); r != "failed" || reason == "" {
		t.Fatalf("unknown = %q/%q, want failed with a reason", r, reason)
	}
	// lock is a real platform action: it succeeds only where rundll32 exists, and maps to
	// an honest failure-with-reason elsewhere. The CI job runs on Linux, where the tool is
	// absent — a silent "succeeded" there would be a lie a real Windows host would repeat
	// when the lock genuinely fails.
	if r, reason := execute("lock", nil); runtime.GOOS == "windows" {
		if r != "succeeded" {
			t.Fatalf("lock = %q, want succeeded on Windows", r)
		}
	} else if r != "failed" || reason == "" {
		t.Fatalf("lock = %q/%q, want a failed ack naming the missing platform tool on %s", r, reason, runtime.GOOS)
	}
	// reboot schedules the platform call and always acks succeeded — it never blocks.
	if r, _ := execute("reboot", nil); r != "succeeded" {
		t.Fatalf("reboot = %q, want succeeded", r)
	}
}

func TestDeviceKeyIsStableAndSane(t *testing.T) {
	a := sha256Hex("host-1")
	b := sha256Hex("host-1")
	if a != b || len(a) != 64 {
		t.Fatalf("device key must be deterministic 64-hex: %q %q", a, b)
	}
	if sha256Hex("host-1") == sha256Hex("host-2") {
		t.Fatal("distinct hosts must derive distinct keys")
	}
}
