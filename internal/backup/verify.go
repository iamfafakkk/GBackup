package backup

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
)

// VerifyGzipAndHash validates a .gz file's CRC/stream integrity (equivalent to `gzip -t`)
// while computing its SHA-256 hex checksum in a single pass.
func VerifyGzipAndHash(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	hasher := sha256.New()
	tee := io.TeeReader(f, hasher)

	gz, err := gzip.NewReader(tee)
	if err != nil {
		return "", fmt.Errorf("arsip gzip tidak valid: %w", err)
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		_ = gz.Close()
		return "", fmt.Errorf("arsip gzip korup: %w", err)
	}
	if err := gz.Close(); err != nil {
		return "", fmt.Errorf("footer gzip korup: %w", err)
	}
	// Drain any trailing bytes so hash covers the whole file
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}
