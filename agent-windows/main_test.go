package main

import "testing"

func TestExecuteMapsCommandsHonestly(t *testing.T) {
	// message: acked succeeded and logged; no secret or prompt in the ack.
	if r, _ := execute("message", map[string]any{"text": "hi"}); r != "succeeded" {
		t.Fatalf("message = %q, want succeeded", r)
	}
	// An unknown command is acked failed with a reason, never executed half-way.
	if r, reason := execute("load_and_wipe", nil); r != "failed" || reason == "" {
		t.Fatalf("unknown = %q/%q, want failed with a reason", r, reason)
	}
	// lock/reboot are real platform actions; the ack path returns without error for them.
	if r, _ := execute("lock", nil); r != "succeeded" {
		t.Fatalf("lock = %q, want succeeded", r)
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
