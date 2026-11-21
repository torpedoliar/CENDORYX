// Package secretbox encrypts small secrets at rest (SMTP passwords, bot tokens, private
// keys) with AES-256-GCM under the installation master key. The master key lives only in
// the bootstrap file the installer writes; the database holds ciphertext.
//
// Every value is sealed with an associated-data label (the setting key), so a ciphertext
// copied from one setting into another fails to open instead of silently decrypting.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

// KeySize is the master key length (AES-256).
const KeySize = 32

// ErrWrongKey means the ciphertext does not open under this master key: a different key,
// a tampered value, or a value sealed for another label.
var ErrWrongKey = errors.New("secret does not decrypt with this master key")

// Box seals and opens values under one master key.
type Box struct {
	aead cipher.AEAD
}

// New builds a box from a 32-byte master key.
func New(key []byte) (*Box, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("master key must be %d bytes, got %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// ParseKey decodes a base64 (standard or URL-safe) master key.
func ParseKey(b64 string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err := enc.DecodeString(b64); err == nil && len(raw) == KeySize {
			return raw, nil
		}
	}
	return nil, fmt.Errorf("master key must be base64 of %d bytes", KeySize)
}

// NewKey returns a fresh random master key.
func NewKey() ([]byte, error) {
	k := make([]byte, KeySize)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	return k, nil
}

// Seal encrypts plain for label and returns base64(nonce || ciphertext).
func (b *Box) Seal(plain []byte, label string) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := b.aead.Seal(nonce, nonce, plain, []byte(label))
	return base64.StdEncoding.EncodeToString(out), nil
}

// Open reverses Seal. Any mismatch (key, label, tampering) is ErrWrongKey.
func (b *Box) Open(sealed, label string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < b.aead.NonceSize()+b.aead.Overhead() {
		return nil, ErrWrongKey
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], []byte(label))
	if err != nil {
		return nil, ErrWrongKey
	}
	return plain, nil
}
