package scheduler

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"gobackup-web/internal/backup"
	"gobackup-web/internal/models"
	"gobackup-web/internal/notify"
	"gobackup-web/internal/storage"
	"gobackup-web/internal/store"
)

// Scheduler manages cron jobs and manual backup executions with overlap protection.
type Scheduler struct {
	store   *store.Store
	tmpDir  string
	cron    *cron.Cron
	mu      sync.Mutex
	entries map[string]cron.EntryID
	running map[string]bool

	streamMu sync.Mutex
	streams  map[string]*runStream
}

func New(st *store.Store, tmpDir string) *Scheduler {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	return &Scheduler{
		store:   st,
		tmpDir:  tmpDir,
		cron:    cron.New(cron.WithParser(parser)),
		entries: make(map[string]cron.EntryID),
		running: make(map[string]bool),
		streams: make(map[string]*runStream),
	}
}

func (s *Scheduler) TmpDir() string {
	return s.tmpDir
}

func (s *Scheduler) Start() {
	s.Reload()
	s.cron.Start()
}

func (s *Scheduler) Stop() {
	ctx := s.cron.Stop()
	<-ctx.Done()
}

// ValidateSchedule checks whether a cron expression or descriptor is valid.
func ValidateSchedule(expr string) error {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	_, err := parser.Parse(strings.TrimSpace(expr))
	return err
}

// Reload synchronizes all enabled jobs with the cron runner.
func (s *Scheduler) Reload() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for jobID, entryID := range s.entries {
		s.cron.Remove(entryID)
		delete(s.entries, jobID)
	}

	jobs := s.store.ListJobs()
	for _, j := range jobs {
		if !j.Enabled || strings.TrimSpace(j.Schedule) == "" {
			continue
		}
		jobID := j.ID
		entryID, err := s.cron.AddFunc(j.Schedule, func() {
			go s.RunJob(jobID, "schedule")
		})
		if err != nil {
			log.Printf("[scheduler] jadwal tidak valid untuk job %s (%s): %v", j.Name, j.Schedule, err)
			continue
		}
		s.entries[jobID] = entryID
	}
}

// NextRun returns the next scheduled timestamp for a job, if any.
func (s *Scheduler) NextRun(jobID string) *time.Time {
	s.mu.Lock()
	entryID, ok := s.entries[jobID]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	entry := s.cron.Entry(entryID)
	if entry.ID == 0 || entry.Next.IsZero() {
		return nil
	}
	t := entry.Next
	return &t
}

// IsRunning reports whether a job is currently executing.
func (s *Scheduler) IsRunning(jobID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[jobID]
}

// RunJob executes a backup job immediately (either triggered by cron or manually).
func (s *Scheduler) RunJob(jobID, trigger string) (models.BackupRun, error) {
	job, ok := s.store.GetJob(jobID)
	if !ok {
		return models.BackupRun{}, fmt.Errorf("job tidak ditemukan")
	}

	s.mu.Lock()
	if s.running[jobID] {
		s.mu.Unlock()
		return models.BackupRun{}, fmt.Errorf("job %s sedang berjalan", job.Name)
	}
	s.running[jobID] = true
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.running, jobID)
		s.mu.Unlock()
	}()

	settings := s.store.GetSettings()
	loc, locErr := backup.LoadBackupLocation(settings.BackupTimezone)
	if locErr != nil {
		log.Printf("[backup:%s] timezone %q tidak valid (%v), memakai %s", job.Name, settings.BackupTimezone, locErr, backup.DefaultTimezone)
		loc, _ = backup.LoadBackupLocation(backup.DefaultTimezone)
	}
	ts, tsErr := backup.FormatTimestamp(settings.BackupTimestampFormat, loc, time.Now())
	if tsErr != nil {
		log.Printf("[backup:%s] format timestamp %q tidak valid (%v), memakai default", job.Name, settings.BackupTimestampFormat, tsErr)
		ts, _ = backup.FormatTimestamp(backup.DefaultTimestampFormat, loc, time.Now())
	}
	started := time.Now()
	run := models.BackupRun{
		ID:        store.NewID(),
		JobID:     job.ID,
		JobName:   job.Name,
		JobType:   job.Type,
		Trigger:   trigger,
		Status:    "running",
		StartedAt: started,
	}
	_ = s.store.SaveRun(run)
	s.newRunStream(run.ID)

	var logs []string
	addLog := func(format string, a ...any) {
		line := fmt.Sprintf("[%s] %s", time.Now().In(loc).Format("15:04:05"), fmt.Sprintf(format, a...))
		logs = append(logs, line)
		s.emitLog(run.ID, line)
		log.Printf("[backup:%s] %s", job.Name, fmt.Sprintf(format, a...))
	}

	finish := func(status string, runErr error) (models.BackupRun, error) {
		fin := time.Now()
		run.Status = status
		run.FinishedAt = &fin
		run.DurationMs = fin.Sub(started).Milliseconds()
		addLog("Selesai dalam %d ms (status: %s)", run.DurationMs, status)
		run.Log = strings.Join(logs, "\n")
		_ = s.store.SaveRun(run)
		s.finishStream(run.ID, run)

		if settings.Notifications.Enabled && (status != "success" || settings.Notifications.NotifyOnSuccess) {
			title := fmt.Sprintf("[GoBackup] %s: %s", strings.ToUpper(status), job.Name)
			msg := fmt.Sprintf("Tipe: %s\nTrigger: %s\nFile: %s\nUkuran: %.2f MB\nDurasi: %.1fs",
				job.Type, trigger, run.Filename, float64(run.SizeBytes)/(1024*1024), float64(run.DurationMs)/1000)
			if run.ChecksumSHA256 != "" {
				msg += fmt.Sprintf("\nSHA-256: %s", run.ChecksumSHA256[:16]+"...")
			}
			if runErr != nil {
				msg += "\nError: " + runErr.Error()
			}
			nCtx, nCancel := context.WithTimeout(context.Background(), 20*time.Second)
			if nErr := notify.Send(nCtx, settings.Notifications, title, msg, status); nErr != nil {
				log.Printf("[notify] gagal mengirim notifikasi: %v", nErr)
			}
			nCancel()
		}
		return run, runErr
	}

	addLog("Memulai backup %s (%s), trigger=%s", job.Name, job.Type, trigger)

	// 1. Pre-backup disk space check
	if freeMB, diskErr := backup.CheckDiskSpace(s.tmpDir, settings.MinFreeDiskMB); diskErr != nil {
		addLog("ERROR disk: %v", diskErr)
		return finish("failed", diskErr)
	} else {
		addLog("Cek disk TMP_DIR OK (%d MB tersedia)", freeMB)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()

	var localPath, remoteName, contentType, jobPrefix string
	var size int64
	var err error

	switch job.Type {
	case models.JobMySQL:
		contentType = "application/gzip"
		jobPrefix = backup.SanitizeName(job.Name) + "-mysql-"
		localPath, remoteName, size, err = backup.DumpMySQL(ctx, job.Name, job.MySQL, s.tmpDir, ts)
	case models.JobFiles:
		contentType = "application/gzip"
		jobPrefix = backup.SanitizeName(job.Name) + "-files-"
		if job.Files != nil && strings.EqualFold(job.Files.SourceMode, "sftp") {
			if job.Files.SFTP != nil {
				addLog("Menarik file remote via SFTP/SSH dari %s...", job.Files.SFTP.Host)
			}
			localPath, remoteName, size, err = backup.ArchiveSFTP(ctx, job.Name, job.Files, s.tmpDir, ts)
		} else {
			localPath, remoteName, size, err = backup.ArchiveFiles(ctx, job.Name, job.Files, s.tmpDir, ts)
		}
	case models.JobMikroTik:
		contentType = "application/gzip"
		jobPrefix = backup.SanitizeName(job.Name) + "-mikrotik-"
		if job.MikroTik != nil {
			addLog("Mengekspor konfigurasi MikroTik via SSH dari %s...", job.MikroTik.Host)
		}
		localPath, remoteName, size, err = backup.ExportMikroTik(ctx, job.Name, job.MikroTik, s.tmpDir, ts)
	default:
		err = fmt.Errorf("tipe job tidak dikenal: %s", job.Type)
	}

	if err != nil {
		addLog("ERROR pembuatan arsip: %v", err)
		return finish("failed", err)
	}

	defer func() {
		if localPath != "" {
			if rmErr := os.Remove(localPath); rmErr != nil && !os.IsNotExist(rmErr) {
				log.Printf("[cleanup] gagal hapus file temp %s: %v", localPath, rmErr)
			}
		}
	}()

	// 2. Verify gzip integrity + compute SHA-256 checksum in a single streaming pass
	addLog("Memverifikasi integritas gzip & menghitung SHA-256...")
	shaSum, vErr := backup.VerifyGzipAndHash(localPath)
	if vErr != nil {
		addLog("ERROR verifikasi arsip: %v", vErr)
		return finish("failed", vErr)
	}
	run.ChecksumSHA256 = shaSum
	addLog("Verifikasi OK (SHA-256: %s)", shaSum)

	// 3. Optional streaming chunked AES-256-GCM encryption
	if job.Encrypt {
		addLog("Mengenkripsi arsip dengan AES-256-GCM (streaming 4 MB chunk)...")
		encPath, encSize, encErr := backup.EncryptFile(localPath, job.EncryptKey)
		if encErr != nil {
			addLog("ERROR enkripsi: %v", encErr)
			return finish("failed", encErr)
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
		err := fmt.Errorf("tidak ada destinasi penyimpanan yang dipilih")
		addLog("ERROR: %v", err)
		return finish("failed", err)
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

		prov, err := storage.NewProvider(dest)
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
		return finish("success", nil)
	case okCount > 0 && failCount > 0:
		return finish("partial", fmt.Errorf("sebagian destinasi gagal upload"))
	default:
		return finish("failed", fmt.Errorf("semua destinasi gagal upload"))
	}
}
