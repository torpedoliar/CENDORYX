package remote

import (
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	want := Frame{
		Kind:    FrameKindH264Key,
		Seq:     42,
		TsMs:    1735123456789,
		Payload: []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84},
	}
	raw, err := EncodeFrame(want)
	if err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}
	if len(raw) != HeaderBytes+len(want.Payload) {
		t.Fatalf("encoded len = %d, want %d", len(raw), HeaderBytes+len(want.Payload))
	}
	got, err := DecodeFrame(raw)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if got.Kind != want.Kind || got.Seq != want.Seq || got.TsMs != want.TsMs || !bytes.Equal(got.Payload, want.Payload) {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
}

func TestFrameRejectsBadInputs(t *testing.T) {
	if _, err := DecodeFrame(make([]byte, HeaderBytes-1)); err == nil {
		t.Fatal("truncated header should fail")
	}
	badVer := make([]byte, HeaderBytes)
	badVer[0] = 2
	badVer[1] = FrameKindJPEG
	if _, err := DecodeFrame(badVer); err == nil {
		t.Fatal("unsupported version should fail")
	}
	badKind := make([]byte, HeaderBytes)
	badKind[0] = FrameVersion
	badKind[1] = 99
	if _, err := DecodeFrame(badKind); err == nil {
		t.Fatal("unknown kind should fail")
	}
	if _, err := EncodeFrame(Frame{Kind: FrameKindJPEG, Payload: make([]byte, MaxFramePayloadBytes+1)}); err == nil {
		t.Fatal("oversized payload should fail")
	}
}

func floatPtr(v float64) *float64 { return &v }
func intPtr(v int) *int           { return &v }
func strPtr(v string) *string     { return &v }

func TestInputFrameRoundTripAndValidation(t *testing.T) {
	valid := []InputPayload{
		{Op: "tap", X: floatPtr(0.5), Y: floatPtr(0.25)},
		{Op: "swipe", X1: floatPtr(0.2), Y1: floatPtr(0.8), X2: floatPtr(0.2), Y2: floatPtr(0.2), DurationMs: intPtr(300)},
		{Op: "text", Text: strPtr("wifi setting 123")},
		{Op: "text", Text: strPtr("")},
		{Op: "action", Action: "back"},
		{Op: "action", Action: "home"},
		{Op: "action", Action: "recents"},
	}
	for _, in := range valid {
		raw, err := EncodeInputFrame(7, 1735123456789, in)
		if err != nil {
			t.Fatalf("EncodeInputFrame(%+v): %v", in, err)
		}
		f, err := DecodeFrame(raw)
		if err != nil {
			t.Fatalf("DecodeFrame(%+v): %v", in, err)
		}
		if f.Kind != FrameKindInput {
			t.Fatalf("kind = %d, want %d", f.Kind, FrameKindInput)
		}
		if err := ValidateInputPayload(f.Payload); err != nil {
			t.Fatalf("ValidateInputPayload(%s): %v", string(f.Payload), err)
		}
	}

	invalidPayloads := []string{
		``,
		`{}`,
		`{"op":"tap","x":-0.01,"y":0.5}`,
		`{"op":"tap","x":1.01,"y":0.5}`,
		`{"op":"tap","x":0.5}`,
		`{"op":"tap","x":0.5,"y":0.5,"extra":1}`,
		`{"op":"swipe","x1":0.1,"y1":0.2,"x2":0.3,"y2":0.4,"duration_ms":10}`,
		`{"op":"swipe","x1":0.1,"y1":0.2,"x2":0.3,"y2":0.4,"duration_ms":5000}`,
		`{"op":"action","action":"power"}`,
		`{"op":"text"}`,
		`{"op":"shell","cmd":"rm"}`,
	}
	for _, p := range invalidPayloads {
		if err := ValidateInputPayload([]byte(p)); err == nil {
			t.Fatalf("ValidateInputPayload(%q) unexpectedly succeeded", p)
		}
	}
}
