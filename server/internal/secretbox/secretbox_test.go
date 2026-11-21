package secretbox

import (
	"errors"
	"strings"
	"testing"
)

func box(t *testing.T) *Box {
	t.Helper()
	k, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(k)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSealOpenRoundTripAndNoPlaintext(t *testing.T) {
	b := box(t)
	sealed, err := b.Seal([]byte("hunter2-smtp-pass"), "smtp.password")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "hunter2") {
		t.Fatal("ciphertext carries the plaintext")
	}
	again, _ := b.Seal([]byte("hunter2-smtp-pass"), "smtp.password")
	if again == sealed {
		t.Fatal("two seals of the same value must differ (random nonce)")
	}
	plain, err := b.Open(sealed, "smtp.password")
	if err != nil || string(plain) != "hunter2-smtp-pass" {
		t.Fatalf("open = %q, %v", plain, err)
	}
}

func TestWrongKeyLabelOrTamperingIsErrWrongKey(t *testing.T) {
	a, other := box(t), box(t)
	sealed, _ := a.Seal([]byte("secret"), "telegram.bot_token")
	if _, err := other.Open(sealed, "telegram.bot_token"); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("other key = %v, want ErrWrongKey", err)
	}
	if _, err := a.Open(sealed, "smtp.password"); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("other label = %v, want ErrWrongKey", err)
	}
	if _, err := a.Open("not-base64!!", "x"); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("garbage = %v, want ErrWrongKey", err)
	}
	tampered := []byte(sealed)
	tampered[len(tampered)-3] ^= 0x01
	if _, err := a.Open(string(tampered), "telegram.bot_token"); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("tampered = %v, want ErrWrongKey", err)
	}
}

func TestKeyParsingAndSize(t *testing.T) {
	if _, err := New(make([]byte, 16)); err == nil {
		t.Fatal("a 16-byte key was accepted")
	}
	if _, err := ParseKey("AAAA"); err == nil {
		t.Fatal("a short key was accepted")
	}
	k, err := ParseKey("MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	if err != nil || len(k) != KeySize {
		t.Fatalf("parse = %d, %v", len(k), err)
	}
}
