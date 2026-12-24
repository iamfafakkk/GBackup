package store

import (
	"strings"
	"testing"
)

func TestSecretBoxEncryptDecrypt(t *testing.T) {
	box := newSecretBox("my-master-key-for-testing")
	if !box.enabled() {
		t.Fatal("expected secretBox enabled")
	}

	secret := "s3-super-secret-value"
	enc := box.encrypt(secret)
	if !strings.HasPrefix(enc, encPrefix) {
		t.Fatalf("expected prefix %s, got %q", encPrefix, enc)
	}
	if enc == secret {
		t.Fatal("encrypted value must differ from plaintext")
	}
	// Idempotent on already encrypted values
	if box.encrypt(enc) != enc {
		t.Fatal("encrypting an already encrypted value should be a no-op")
	}
	if got := box.decrypt(enc); got != secret {
		t.Fatalf("decrypt mismatch: got %q, want %q", got, secret)
	}

	disabled := newSecretBox("")
	if disabled.encrypt(secret) != secret {
		t.Fatal("disabled secretBox must leave plaintext untouched")
	}
}
