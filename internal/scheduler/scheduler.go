package scheduler

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"gbackup-web/internal/backup"
	"gbackup-web/internal/models"
	"gbackup-web/internal/storage"
	"gbackup-web/internal/store"
)

// Scheduler manages cron jobs and manual backup executions with overlap protection.
type Scheduler struct {
	store         *store.Store
	tmpDir        string
	cron          *cron.Cron
	mu            sync.Mutex
	entries       map[string]cron.EntryID
	running       map[string]bool
	ingestRunning map[string]bool
	newProvider   func(models.Destination) (storage.Provider, error)

	streamMu sync.Mutex
	streams  map[string]*runStream
}

func New(st *store.Store, tmpDir string) *Scheduler {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	return &Scheduler{
		store:         st,
		tmpDir:        tmpDir,
		cron:          cron.New(cron.WithParser(parser)),
		entries:       make(map[string]cron.EntryID),
		running:       make(map[string]bool),
		ingestRunning: make(map[string]bool),
		newProvider:   storage.NewProvider,
		streams:       make(map[string]*runStream),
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
		if !j.Enabled || strings.TrimSpace(j.Schedule) == "" || j.Type == models.JobIngest {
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

	rs := s.beginRun(job, trigger, store.NewID())
	rs.addLog("Memulai backup %s (%s), trigger=%s", job.Name, job.Type, trigger)

	ts, tsErr := backup.FormatTimestamp(rs.settings.BackupTimestampFormat, rs.loc, time.Now())
	if tsErr != nil {
		rs.addLog("WARN format timestamp %q tidak valid (%v), memakai default", rs.settings.BackupTimestampFormat, tsErr)
		ts, _ = backup.FormatTimestamp(backup.DefaultTimestampFormat, rs.loc, time.Now())
	}

	if freeMB, diskErr := backup.CheckDiskSpace(s.tmpDir, rs.settings.MinFreeDiskMB); diskErr != nil {
		rs.addLog("ERROR disk: %v", diskErr)
		return rs.finish("failed", diskErr)
	} else {
		rs.addLog("Cek disk TMP_DIR OK (%d MB tersedia)", freeMB)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()

	var localPath, remoteName, contentType, jobPrefix string
	var err error

	switch job.Type {
	case models.JobMySQL:
		contentType = "application/gzip"
		jobPrefix = backup.SanitizeName(job.Name) + "-mysql-"
		localPath, remoteName, _, err = backup.DumpMySQL(ctx, job.Name, job.MySQL, s.tmpDir, ts)
	case models.JobFiles:
		contentType = "application/gzip"
		jobPrefix = backup.SanitizeName(job.Name) + "-files-"
		if job.Files != nil && strings.EqualFold(job.Files.SourceMode, "sftp") {
			if job.Files.SFTP != nil {
				rs.addLog("Menarik file remote via SFTP/SSH dari %s...", job.Files.SFTP.Host)
			}
			localPath, remoteName, _, err = backup.ArchiveSFTP(ctx, job.Name, job.Files, s.tmpDir, ts)
		} else {
			localPath, remoteName, _, err = backup.ArchiveFiles(ctx, job.Name, job.Files, s.tmpDir, ts)
		}
	case models.JobMikroTik:
		contentType = "application/gzip"
		jobPrefix = backup.SanitizeName(job.Name) + "-mikrotik-"
		if job.MikroTik != nil {
			rs.addLog("Mengekspor konfigurasi MikroTik via SSH dari %s...", job.MikroTik.Host)
		}
		localPath, remoteName, _, err = backup.ExportMikroTik(ctx, job.Name, job.MikroTik, s.tmpDir, ts)
	default:
		err = fmt.Errorf("tipe job tidak dikenal: %s", job.Type)
	}

	if err != nil {
		rs.addLog("ERROR pembuatan arsip: %v", err)
		return rs.finish("failed", err)
	}

	status, procErr := s.processArtifact(ctx, job, &rs.run, localPath, remoteName, contentType, jobPrefix, true, rs.addLog)
	return rs.finish(status, procErr)
}
