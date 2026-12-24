package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"gbackup-web/internal/backup"
	"gbackup-web/internal/models"
	"gbackup-web/internal/scheduler"
)

const (
	ingestTokenPrefix = "gbk_"
	maxIngestBytes    = 512 << 20 // 512 MiB
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (s *Server) handleIngestToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, ok := s.store.GetJob(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job tidak ditemukan"})
		return
	}
	if job.Type != models.JobIngest {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "token hanya untuk job ingest"})
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal membuat token"})
		return
	}
	token := ingestTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	if err := s.store.SetIngestToken(id, sha256Hex(token)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal menyimpan token"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func ingestUnauthorized(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("jobID")

	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const bearer = "Bearer "
	if !strings.HasPrefix(auth, bearer) {
		ingestUnauthorized(w)
		return
	}
	token := strings.TrimSpace(auth[len(bearer):])
	job, ok := s.store.GetJob(jobID)
	if !ok || job.Type != models.JobIngest || !strings.HasPrefix(token, ingestTokenPrefix) {
		ingestUnauthorized(w)
		return
	}
	storedHash, ok := s.store.GetIngestToken(jobID)
	if !ok || subtle.ConstantTimeCompare([]byte(storedHash), []byte(sha256Hex(token))) != 1 {
		ingestUnauthorized(w)
		return
	}
	if !job.Enabled {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "job ingest nonaktif"})
		return
	}

	if r.ContentLength > maxIngestBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "file melebihi batas 512 MB"})
		return
	}
	settings := s.store.GetSettings()
	if _, diskErr := backup.CheckDiskSpace(s.scheduler.TmpDir(), settings.MinFreeDiskMB); diskErr != nil {
		writeJSON(w, http.StatusInsufficientStorage, map[string]string{"error": diskErr.Error()})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxIngestBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format multipart tidak valid: " + err.Error()})
		return
	}

	var tempPath, filename string
	tempDir := s.scheduler.TmpDir()
	_ = os.MkdirAll(tempDir, 0o700)

	for {
		part, partErr := mr.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}
		if partErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(partErr, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "file melebihi batas 512 MB"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "gagal membaca multipart: " + partErr.Error()})
			return
		}
		if part.FormName() != "file" {
			_ = part.Close()
			continue
		}
		filename = part.FileName()
		if q := strings.TrimSpace(r.URL.Query().Get("filename")); q != "" {
			filename = q
		}
		f, createErr := os.CreateTemp(tempDir, "gbackup-ingest-*.tmp")
		if createErr != nil {
			_ = part.Close()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal membuat file sementara: " + createErr.Error()})
			return
		}
		tempPath = f.Name()
		n, copyErr := io.Copy(f, part)
		_ = part.Close()
		closeErr := f.Close()
		if copyErr != nil {
			_ = os.Remove(tempPath)
			var maxErr *http.MaxBytesError
			if errors.As(copyErr, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "file melebihi batas 512 MB"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "gagal menerima file: " + copyErr.Error()})
			return
		}
		if closeErr != nil {
			_ = os.Remove(tempPath)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal menyimpan file sementara"})
			return
		}
		if n == 0 {
			_ = os.Remove(tempPath)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "file kosong"})
			return
		}
		break
	}
	if tempPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "part file wajib diisi"})
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idemKey) > 200 {
		_ = os.Remove(tempPath)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Idempotency-Key terlalu panjang"})
		return
	}

	handedOff := false
	defer func() {
		if !handedOff {
			_ = os.Remove(tempPath)
		}
	}()
	handedOff = true

	runID, _, startErr := s.scheduler.StartIngest(jobID, r.URL.Query().Get("source"), filename, tempPath, idemKey)
	if startErr != nil {
		switch {
		case errors.Is(startErr, scheduler.ErrIngestBusy):
			writeJSON(w, http.StatusConflict, map[string]string{"error": startErr.Error()})
		case errors.Is(startErr, scheduler.ErrIngestDisabled):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": startErr.Error()})
		case errors.Is(startErr, scheduler.ErrIngestInvalid):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": startErr.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": startErr.Error()})
		}
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"run_id": runID, "status": "accepted"})
}
