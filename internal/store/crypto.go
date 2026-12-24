package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"strings"
)

const encPrefix = "enc:v1:"

// secretBox optionally encrypts sensitive credentials stored inside SQLite at rest.
type secretBox struct {
	key []byte // 32 bytes when enabled; nil when disabled
}

func newSecretBox(masterKey string) *secretBox {
	mk := strings.TrimSpace(masterKey)
	if mk == "" {
		return &secretBox{}
	}
	sum := sha256.Sum256([]byte(mk))
	return &secretBox{key: sum[:]}
}

func (b *secretBox) enabled() bool {
	return len(b.key) == 32
}

func (b *secretBox) encrypt(plain string) string {
	if !b.enabled() || plain == "" || strings.HasPrefix(plain, encPrefix) {
		return plain
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return plain
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return plain
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return plain
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return encPrefix + base64.StdEncoding.EncodeToString(sealed)
}

func (b *secretBox) decrypt(val string) string {
	if !strings.HasPrefix(val, encPrefix) || !b.enabled() {
		return val
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(val, encPrefix))
	if err != nil {
		return val
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return val
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(raw) < gcm.NonceSize() {
		return val
	}
	ns := gcm.NonceSize()
	plain, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return val
	}
	return string(plain)
}
