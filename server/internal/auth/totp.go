package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"strings"
	"time"
)

const (
	totpDigits = 6
	totpPeriod = 30 // seconds
	totpWindow = 1  // accept previous and next step for clock skew
)

var ErrInvalidTOTP = errors.New("invalid one-time code")

// NewTOTPSecret returns a 160-bit base32 secret without padding.
func NewTOTPSecret() (string, error) {
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
}

// TOTPCode computes the RFC 6238 code for a counter value.
func TOTPCode(secret string, counter uint64) (string, error) {
	norm := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(norm)
	if err != nil {
		return "", err
	}
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := (uint32(sum[offset])&0x7f)<<24 |
		uint32(sum[offset+1])<<16 |
		uint32(sum[offset+2])<<8 |
		uint32(sum[offset+3])
	mod := uint32(1)
	for i := 0; i < totpDigits; i++ {
		mod *= 10
	}
	code := value % mod
	s := itoa(int(code))
	for len(s) < totpDigits {
		s = "0" + s
	}
	return s, nil
}

// VerifyTOTPWithStep checks a code against the secret at the given time, allowing one step
// of drift, and returns the matched 30-second time-step counter.
func VerifyTOTPWithStep(secret, code string, now time.Time) (int64, error) {
	code = strings.TrimSpace(code)
	if len(code) != totpDigits {
		return 0, ErrInvalidTOTP
	}
	counter := now.Unix() / totpPeriod
	for delta := -totpWindow; delta <= totpWindow; delta++ {
		step := counter + int64(delta)
		if step < 0 {
			continue
		}
		want, err := TOTPCode(secret, uint64(step))
		if err != nil {
			return 0, ErrInvalidTOTP
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return step, nil
		}
	}
	return 0, ErrInvalidTOTP
}

// VerifyTOTP checks a code against the secret at the given time, allowing one step of drift.
func VerifyTOTP(secret, code string, now time.Time) error {
	_, err := VerifyTOTPWithStep(secret, code, now)
	return err
}
