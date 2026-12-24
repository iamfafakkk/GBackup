package backup

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	encMagic     = "GBENC1"
	encChunkSize = 4 * 1024 * 1024 // 4 MB streaming chunk (anti-OOM)
)

// EncryptFile streams srcPath into srcPath+".enc" using chunked AES-256-GCM
// so large archives never get loaded fully into RAM.
// Format: "GBENC1" (6 bytes) + chunkSize (uint32 BE) + repeated [12-byte nonce][uint32 BE len][ciphertext+tag].
func EncryptFile(srcPath, passphrase string) (string, int64, error) {
	if passphrase == "" {
		return "", 0, fmt.Errorf("passphrase enkripsi wajib diisi")
	}

	in, err := os.Open(srcPath)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()

	encPath := srcPath + ".enc"
	out, err := os.OpenFile(encPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, err
	}
	defer out.Close()

	bw := bufio.NewWriterSize(out, 256*1024)
	if _, err := bw.WriteString(encMagic); err != nil {
		_ = os.Remove(encPath)
		return "", 0, err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], encChunkSize)
	if _, err := bw.Write(hdr[:]); err != nil {
		_ = os.Remove(encPath)
		return "", 0, err
	}

	key := sha256.Sum256([]byte(passphrase))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		_ = os.Remove(encPath)
		return "", 0, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		_ = os.Remove(encPath)
		return "", 0, err
	}

	buf := make([]byte, encChunkSize)
	nonce := make([]byte, gcm.NonceSize())
	var lenBuf [4]byte

	for {
		n, readErr := io.ReadFull(in, buf)
		if n > 0 {
			if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
				_ = os.Remove(encPath)
				return "", 0, err
			}
			sealed := gcm.Seal(nil, nonce, buf[:n], nil)
			binary.BigEndian.PutUint32(lenBuf[:], uint32(len(sealed)))
			if _, err := bw.Write(nonce); err != nil {
				_ = os.Remove(encPath)
				return "", 0, err
			}
			if _, err := bw.Write(lenBuf[:]); err != nil {
				_ = os.Remove(encPath)
				return "", 0, err
			}
			if _, err := bw.Write(sealed); err != nil {
				_ = os.Remove(encPath)
				return "", 0, err
			}
		}
		if readErr == io.EOF || errors.Is(readErr, io.ErrUnexpectedEOF) {
			break
		}
		if readErr != nil {
			_ = os.Remove(encPath)
			return "", 0, readErr
		}
	}

	if err := bw.Flush(); err != nil {
		_ = os.Remove(encPath)
		return "", 0, err
	}
	fi, err := out.Stat()
	if err != nil {
		return "", 0, err
	}
	return encPath, fi.Size(), nil
}
