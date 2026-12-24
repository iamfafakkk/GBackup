package scheduler

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"gbackup-web/internal/backup"
	"gbackup-web/internal/models"
	"gbackup-web/internal/notify"
)

type runSession struct {
	s        *Scheduler
	job      models.BackupJob
	run      models.BackupRun
	trigger  string
	settings models.AppSettings
	loc      *time.Location
	logs     []string
}

func (s *Scheduler) beginRun(job models.BackupJob, trigger, runID string) *runSession {
	settings := s.store.GetSettings()
	loc, locErr := backup.LoadBackupLocation(settings.BackupTimezone)
	if locErr != nil {
		log.Printf("[backup:%s] timezone %q tidak valid (%v), memakai %s", job.Name, settings.BackupTimezone, locErr, backup.DefaultTimezone)
		loc, _ = backup.LoadBackupLocation(backup.DefaultTimezone)
	}
	started := time.Now()
	run := models.BackupRun{
		ID:        runID,
		JobID:     job.ID,
		JobName:   job.Name,
		JobType:   job.Type,
		Trigger:   trigger,
		Status:    "running",
		StartedAt: started,
	}
	_ = s.store.SaveRun(run)
	s.newRunStream(run.ID)
	return &runSession{
		s:        s,
		job:      job,
		run:      run,
		trigger:  trigger,
		settings: settings,
		loc:      loc,
	}
}

func (rs *runSession) addLog(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	line := fmt.Sprintf("[%s] %s", time.Now().In(rs.loc).Format("15:04:05"), msg)
	rs.logs = append(rs.logs, line)
	rs.s.emitLog(rs.run.ID, line)
	log.Printf("[backup:%s] %s", rs.job.Name, msg)
}

func (rs *runSession) finish(status string, runErr error) (models.BackupRun, error) {
	fin := time.Now()
	rs.run.Status = status
	rs.run.FinishedAt = &fin
	rs.run.DurationMs = fin.Sub(rs.run.StartedAt).Milliseconds()
	rs.addLog("Selesai dalam %d ms (status: %s)", rs.run.DurationMs, status)
	rs.run.Log = strings.Join(rs.logs, "\n")
	_ = rs.s.store.SaveRun(rs.run)
	rs.s.finishStream(rs.run.ID, rs.run)

	if rs.settings.Notifications.Enabled && (status != "success" || rs.settings.Notifications.NotifyOnSuccess) {
		title := fmt.Sprintf("[GBackup] %s: %s", strings.ToUpper(status), rs.job.Name)
		msg := fmt.Sprintf("Tipe: %s\nTrigger: %s\nFile: %s\nUkuran: %.2f MB\nDurasi: %.1fs",
			rs.job.Type, rs.trigger, rs.run.Filename, float64(rs.run.SizeBytes)/(1024*1024), float64(rs.run.DurationMs)/1000)
		if rs.run.ChecksumSHA256 != "" {
			msg += fmt.Sprintf("\nSHA-256: %s...", rs.run.ChecksumSHA256[:16])
		}
		if runErr != nil {
			msg += "\nError: " + runErr.Error()
		}
		nCtx, nCancel := context.WithTimeout(context.Background(), 20*time.Second)
		if nErr := notify.Send(nCtx, rs.settings.Notifications, title, msg, status); nErr != nil {
			log.Printf("[notify] gagal mengirim notifikasi: %v", nErr)
		}
		nCancel()
	}
	return rs.run, runErr
}

// processArtifact verifies, encrypts (optional), uploads to all destinations with
// retries, and prunes per jobPrefix. It returns the final status for runSession.finish.
func (s *Scheduler) processArtifact(ctx context.Context, job models.BackupJob, run *models.BackupRun, localPath, remoteName, contentType, jobPrefix string, verifyGzip bool, addLog func(string, ...any)) (string, error) {
	defer func() {
		if localPath != "" {
			if rmErr := os.Remove(localPath); rmErr != nil && !os.IsNotExist(rmErr) {
				log.Printf("[cleanup] gagal hapus file temp %s: %v", localPath, rmErr)
			}
		}
	}()

	st, err := os.Stat(localPath)
	if err != nil {
		addLog("ERROR membaca file: %v", err)
		return "failed", err
	}
	size := st.Size()

	var shaSum string
	if verifyGzip {
		addLog("Memverifikasi integritas gzip & menghitung SHA-256...")
		shaSum, err = backup.VerifyGzipAndHash(localPath)
		if err != nil {
			addLog("ERROR verifikasi arsip: %v", err)
			return "failed", err
		}
	} else {
		addLog("Menghitung SHA-256 file...")
		shaSum, size, err = backup.HashFile(localPath)
		if err != nil {
			addLog("ERROR verifikasi file: %v", err)
			return "failed", err
		}
	}
	if size <= 0 {
		err = fmt.Errorf("file kosong")
		addLog("ERROR verifikasi file: %v", err)
		return "failed", err
	}
	run.ChecksumSHA256 = shaSum
	addLog("Verifikasi OK (SHA-256: %s)", shaSum)

	if job.Encrypt {
		addLog("Mengenkripsi arsip dengan AES-256-GCM (streaming 4 MB chunk)...")
		encPath, encSize, encErr := backup.EncryptFile(localPath, job.EncryptKey)
		if encErr != nil {
			addLog("ERROR enkripsi: %v", encErr)
			return "failed", encErr
		}
		_ = os.Remove(localPath)
		localPath = encPath
		remoteName = remoteName + ".enc"
		contentType = "application/octet-stream"
		size = encSize
		run.Encrypted = true
		addLog("Enkripsi selesai: %s (%.2f MB)", remoteName, float64(size)/(1024*1024))
	} else {
		addLog("Arsip siap: %s (%.2f MB)", remoteName, float64(size)/(1024*1024))
	}

	run.Filename = remoteName
	run.SizeBytes = size

	if len(job.DestinationIDs) == 0 {
		err = fmt.Errorf("tidak ada destinasi penyimpanan yang dipilih")
		addLog("ERROR: %v", err)
		return "failed", err
	}

	okCount := 0
	failCount := 0
	retryDelays := []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}

	for _, did := range job.DestinationIDs {
		dest, exists := s.store.GetDestination(did)
		if !exists {
			failCount++
			addLog("ERROR: destinasi ID %s tidak ditemukan", did)
			run.UploadDetails = append(run.UploadDetails, "unknown: gagal (tidak ditemukan)")
			continue
		}
		run.Destinations = append(run.Destinations, dest.Name)

		prov, err := s.newProvider(dest)
		if err != nil {
			failCount++
			addLog("ERROR init %s (%s): %v", dest.Name, dest.Type, err)
			run.UploadDetails = append(run.UploadDetails, fmt.Sprintf("%s: gagal (%v)", dest.Name, err))
			continue
		}

		addLog("Mengunggah ke %s (%s)...", dest.Name, strings.ToUpper(string(dest.Type)))
		var loc string
		var uploadErr error
		maxAttempts := len(retryDelays)
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			loc, uploadErr = prov.Upload(ctx, localPath, remoteName, contentType)
			if uploadErr == nil {
				break
			}
			if attempt < maxAttempts {
				delay := retryDelays[attempt-1]
				addLog("WARN upload %s percobaan %d/%d gagal (%v), coba lagi dalam %s...", dest.Name, attempt, maxAttempts, uploadErr, delay)
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					uploadErr = ctx.Err()
					attempt = maxAttempts
				}
			}
		}

		if uploadErr != nil {
			failCount++
			addLog("ERROR upload %s setelah %d percobaan: %v", dest.Name, maxAttempts, uploadErr)
			run.UploadDetails = append(run.UploadDetails, fmt.Sprintf("%s: gagal (%v)", dest.Name, uploadErr))
			continue
		}

		okCount++
		addLog("SUKSES upload %s -> %s", dest.Name, loc)
		run.UploadDetails = append(run.UploadDetails, fmt.Sprintf("%s: sukses (%s)", dest.Name, loc))

		if job.RetentionCount > 0 {
			deleted, pruneErr := prov.Prune(ctx, jobPrefix, job.RetentionCount)
			if pruneErr != nil {
				addLog("WARN retensi %s: %v", dest.Name, pruneErr)
			} else if deleted > 0 {
				addLog("Retensi %s: menghapus %d backup lama (simpan %d terbaru)", dest.Name, deleted, job.RetentionCount)
			}
		}
	}

	switch {
	case okCount > 0 && failCount == 0:
		return "success", nil
	case okCount > 0 && failCount > 0:
		return "partial", fmt.Errorf("sebagian destinasi gagal upload")
	default:
		return "failed", fmt.Errorf("semua destinasi gagal upload")
	}
}
