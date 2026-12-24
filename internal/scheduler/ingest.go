package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"
	"unicode"

	"gbackup-web/internal/backup"
	"gbackup-web/internal/models"
	"gbackup-web/internal/store"
)

var (
	ErrIngestInvalid  = errors.New("job ingest tidak valid")
	ErrIngestDisabled = errors.New("job ingest nonaktif")
	ErrIngestBusy     = errors.New("source sedang diproses")
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func ingestSourceKey(source string) (raw, key string) {
	raw = strings.Trim(strings.TrimSpace(source), "/")
	if raw == "" {
		raw = "default"
	}
	if len(raw) > 200 {
		raw = string([]rune(raw)[:200])
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == '/' })
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.ToLower(strings.TrimSpace(p))
		var b strings.Builder
		for _, r := range p {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
				b.WriteRune(r)
			}
		}
		seg := strings.Trim(b.String(), "-")
		if seg != "" {
			cleaned = append(cleaned, seg)
		}
	}
	slug := strings.Join(cleaned, "-")
	if slug == "" {
		slug = "default"
	}
	if len(slug) > 40 {
		slug = strings.Trim(slug[:40], "-")
	}
	return raw, slug + "-" + sha256Hex(raw)[:8]
}

func sanitizeIngestFilename(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	name = path.Base(name)
	if name == "." || name == "/" {
		return "file"
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), ".-")
	if out == "" {
		return "file"
	}
	if len(out) > 120 {
		out = string([]rune(out)[len([]rune(out))-120:])
	}
	return out
}

// StartIngest validates an ingest job, reserves idempotency, creates the run, and
// processes the staged file in the background. It takes ownership of stagedPath:
// the file is removed on every path (duplicate, error, or after processing).
func (s *Scheduler) StartIngest(jobID, source, filename, stagedPath, idemKey string) (string, bool, error) {
	job, ok := s.store.GetJob(jobID)
	if !ok || job.Type != models.JobIngest {
		_ = os.Remove(stagedPath)
		return "", false, ErrIngestInvalid
	}
	if !job.Enabled {
		_ = os.Remove(stagedPath)
		return "", false, ErrIngestDisabled
	}
	if strings.TrimSpace(job.Schedule) != "" || len(job.DestinationIDs) == 0 {
		_ = os.Remove(stagedPath)
		return "", false, ErrIngestInvalid
	}

	idemKey = strings.TrimSpace(idemKey)
	if idemKey == "" {
		idemKey = store.NewID()
	}
	idemHash := sha256Hex(idemKey)
	if existing, found := s.store.GetIngestRequest(jobID, idemHash); found {
		_ = os.Remove(stagedPath)
		return existing, true, nil
	}

	rawSource, sourceKey := ingestSourceKey(source)
	cleanName := sanitizeIngestFilename(filename)
	lockKey := jobID + "|" + sourceKey

	s.mu.Lock()
	if s.ingestRunning[lockKey] {
		s.mu.Unlock()
		_ = os.Remove(stagedPath)
		return "", false, ErrIngestBusy
	}
	s.ingestRunning[lockKey] = true
	s.mu.Unlock()

	releaseLock := func() {
		s.mu.Lock()
		delete(s.ingestRunning, lockKey)
		s.mu.Unlock()
	}

	runID := store.NewID()
	existing, reserved, err := s.store.ReserveIngestRequest(jobID, idemHash, runID)
	if err != nil {
		releaseLock()
		_ = os.Remove(stagedPath)
		return "", false, err
	}
	if !reserved {
		releaseLock()
		_ = os.Remove(stagedPath)
		return existing, true, nil
	}

	rs := s.beginRun(job, "ingest", runID)
	jobPrefix := backup.SanitizeName(job.Name) + "-ingest-" + sourceKey + "-"
	verifyGzip := strings.HasSuffix(strings.ToLower(cleanName), ".gz")
	contentType := "application/octet-stream"
	if verifyGzip {
		contentType = "application/gzip"
	}

	go func() {
		defer releaseLock()
		defer func() {
			if rmErr := os.Remove(stagedPath); rmErr != nil && !os.IsNotExist(rmErr) {
				rs.addLog("WARN gagal hapus file sementara: %v", rmErr)
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()

		rs.addLog("Menerima file %s dari source %s (%s)", cleanName, rawSource, job.Type)
		ts, tsErr := backup.FormatTimestamp(rs.settings.BackupTimestampFormat, rs.loc, time.Now())
		if tsErr != nil {
			rs.addLog("WARN format timestamp %q tidak valid (%v), memakai default", rs.settings.BackupTimestampFormat, tsErr)
			ts, _ = backup.FormatTimestamp(backup.DefaultTimestampFormat, rs.loc, time.Now())
		}
		remoteName := fmt.Sprintf("%s%s-%s-%s", jobPrefix, ts, runID, cleanName)

		status, procErr := s.processArtifact(ctx, job, &rs.run, stagedPath, remoteName, contentType, jobPrefix, verifyGzip, rs.addLog)
		rs.finish(status, procErr)
	}()

	return runID, false, nil
}
