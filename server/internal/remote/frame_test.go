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
