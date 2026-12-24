package backup

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyGzipAndHash(t *testing.T) {
	dir := t.TempDir()
	gzPath := filepath.Join(dir, "sample.sql.gz")

	var raw bytes.Buffer
	raw.WriteString("CREATE TABLE t (id INT); INSERT INTO t VALUES (1);\n")

	f, err := os.Create(gzPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	if _, err := gw.Write(raw.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	gotHash, err := VerifyGzipAndHash(gzPath)
	if err != nil {
		t.Fatalf("expected valid gzip, got error: %v", err)
	}
	if len(gotHash) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got %q", gotHash)
	}

	// Corrupt file check
	badPath := filepath.Join(dir, "corrupt.sql.gz")
	if err := os.WriteFile(badPath, []byte("not-a-gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyGzipAndHash(badPath); err == nil {
		t.Fatal("expected error for corrupt gzip file")
	}
}

func TestEncryptFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "payload.bin")
	payload := bytes.Repeat([]byte("gobackup-chunk-test-"), 250000) // ~5 MB (> 4 MB chunk)
	if err := os.WriteFile(srcPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	pass := "super-secret-passphrase"
	encPath, encSize, err := EncryptFile(srcPath, pass)
	if err != nil {
		t.Fatalf("EncryptFile failed: %v", err)
	}
	if encSize <= int64(len(payload)) {
		t.Fatalf("expected encrypted size > plaintext size, got %d <= %d", encSize, len(payload))
	}

	// Decrypt using the documented GBENC1 format
	in, err := os.Open(encPath)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()

	magic := make([]byte, 6)
	if _, err := io.ReadFull(in, magic); err != nil {
		t.Fatal(err)
	}
	if string(magic) != encMagic {
		t.Fatalf("magic mismatch: got %q", string(magic))
	}
	var hdr [4]byte
	if _, err := io.ReadFull(in, hdr[:]); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(hdr[:]) != encChunkSize {
		t.Fatalf("chunk size mismatch")
	}

	key := sha256.Sum256([]byte(pass))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}

	var plain bytes.Buffer
	nonce := make([]byte, gcm.NonceSize())
	for {
		_, err := io.ReadFull(in, nonce)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var lenBuf [4]byte
		if _, err := io.ReadFull(in, lenBuf[:]); err != nil {
			t.Fatal(err)
		}
		ct := make([]byte, binary.BigEndian.Uint32(lenBuf[:]))
		if _, err := io.ReadFull(in, ct); err != nil {
			t.Fatal(err)
		}
		dec, err := gcm.Open(nil, nonce, ct, nil)
		if err != nil {
			t.Fatalf("decrypt failed: %v", err)
		}
		plain.Write(dec)
	}

	if !bytes.Equal(plain.Bytes(), payload) {
		t.Fatalf("round-trip plaintext mismatch (got %d bytes, want %d)", plain.Len(), len(payload))
	}
}

func TestCleanupStaleTemp(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "old.sql.gz"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "old.tar.gz.enc"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("x"), 0o600)

	removed, err := CleanupStaleTemp(dir)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("expected 2 removed, got %d", removed)
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.txt")); err != nil {
		t.Fatalf("expected keep.txt to remain")
	}
}
