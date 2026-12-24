package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gbackup-web/internal/models"
	"gbackup-web/internal/storage"
	"gbackup-web/internal/store"
)

type fakeUpload struct {
	remoteName  string
	contentType string
	data        []byte
}

type fakeProvider struct {
	mu       sync.Mutex
	uploads  []fakeUpload
	prunes   []string
	retainNs []int
	block    chan struct{}
	started  chan struct{}
	once     sync.Once
}

func (f *fakeProvider) Test(context.Context) error { return nil }
func (f *fakeProvider) Upload(_ context.Context, localPath, remoteName, contentType string) (string, error) {
	if f.started != nil {
		f.once.Do(func() { close(f.started) })
	}
	if f.block != nil {
		<-f.block
	}
	b, err := os.ReadFile(localPath)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	f.uploads = append(f.uploads, fakeUpload{remoteName: remoteName, contentType: contentType, data: b})
	f.mu.Unlock()
	return "s3://bucket/" + remoteName, nil
}
func (f *fakeProvider) Prune(_ context.Context, prefix string, retain int) (int, error) {
	f.mu.Lock()
	f.prunes = append(f.prunes, prefix)
	f.retainNs = append(f.retainNs, retain)
	f.mu.Unlock()
	return 0, nil
}
func (f *fakeProvider) List(context.Context, string) ([]models.RemoteFile, error) {
	return nil, nil
}
func (f *fakeProvider) Open(context.Context, string) (io.ReadCloser, string, int64, error) {
	return nil, "", 0, errors.New("not implemented")
}
func (f *fakeProvider) Delete(context.Context, string) error { return nil }

func writeStaged(t *testing.T, dir, content string) string {
	t.Helper()
	f, err := os.CreateTemp(dir, "gbackup-ingest-*.tmp")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

func waitRun(t *testing.T, st *store.Store, runID string) models.BackupRun {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range st.ListRuns(50) {
			if r.ID == runID && r.Status != "running" {
				return r
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("run %s tidak selesai", runID)
	return models.BackupRun{}
}

func TestIngestUploadAndIdempotency(t *testing.T) {
	t.Setenv("MASTER_KEY", "test-master-key")
	st, err := store.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	dest, err := st.UpsertDestination(models.Destination{Name: "Fake", Type: models.DestS3})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := st.UpsertJob(models.BackupJob{Name: "GOLTKIT Push", Type: models.JobIngest, Enabled: true, DestinationIDs: []string{dest.ID}, RetentionCount: 2})

	fp := &fakeProvider{}
	sched := New(st, t.TempDir())
	sched.newProvider = func(models.Destination) (storage.Provider, error) { return fp, nil }

	staged := writeStaged(t, sched.TmpDir(), "config-a")
	runID, dup, err := sched.StartIngest(job.ID, "tenant1/12", "startrun.dat", staged, "idem-1")
	if err != nil || dup {
		t.Fatalf("StartIngest err=%v dup=%v", err, dup)
	}
	run := waitRun(t, st, runID)
	if run.Status != "success" || run.Trigger != "ingest" || run.JobType != models.JobIngest {
		t.Fatalf("unexpected run: %+v", run)
	}
	wantSum := sha256.Sum256([]byte("config-a"))
	if run.ChecksumSHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("checksum mismatch: %s", run.ChecksumSHA256)
	}
	fp.mu.Lock()
	if len(fp.uploads) != 1 {
		t.Fatalf("expected 1 upload, got %d", len(fp.uploads))
	}
	first := fp.uploads[0]
	if len(fp.prunes) != 1 {
		t.Fatalf("expected 1 prune, got %d", len(fp.prunes))
	}
	firstPrefix := fp.prunes[0]
	fp.mu.Unlock()
	if !strings.HasPrefix(first.remoteName, firstPrefix) || !strings.Contains(first.remoteName, "startrun.dat") {
		t.Fatalf("unexpected remote name %q vs prefix %q", first.remoteName, firstPrefix)
	}
	if string(first.data) != "config-a" {
		t.Fatalf("uploaded data mismatch: %q", string(first.data))
	}

	// Duplicate idempotency key returns the same run without another upload.
	staged2 := writeStaged(t, sched.TmpDir(), "config-b")
	dupRun, dup, err := sched.StartIngest(job.ID, "tenant1/12", "startrun.dat", staged2, "idem-1")
	if err != nil || !dup || dupRun != runID {
		t.Fatalf("duplicate: run=%s dup=%v err=%v", dupRun, dup, err)
	}
	if _, statErr := os.Stat(staged2); !os.IsNotExist(statErr) {
		t.Fatalf("duplicate staged file should be removed")
	}

	// Different source gets a different retention prefix.
	staged3 := writeStaged(t, sched.TmpDir(), "config-c")
	runID3, _, err := sched.StartIngest(job.ID, "tenant1/13", "startrun.dat", staged3, "idem-2")
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, st, runID3)
	fp.mu.Lock()
	if len(fp.prunes) != 2 || fp.prunes[0] == fp.prunes[1] {
		t.Fatalf("expected distinct per-source prefixes, got %v", fp.prunes)
	}
	fp.mu.Unlock()
}

func TestIngestValidationEncryptionAndBusy(t *testing.T) {
	t.Setenv("MASTER_KEY", "test-master-key")
	st, err := store.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	dest, err := st.UpsertDestination(models.Destination{Name: "Fake", Type: models.DestS3})
	if err != nil {
		t.Fatal(err)
	}

	disabled, _ := st.UpsertJob(models.BackupJob{Name: "Disabled", Type: models.JobIngest, Enabled: false, DestinationIDs: []string{dest.ID}})
	runID, _, err := New(st, t.TempDir()).StartIngest(disabled.ID, "", "x.dat", writeStaged(t, t.TempDir(), "x"), "k")
	if !errors.Is(err, ErrIngestDisabled) || runID != "" {
		t.Fatalf("expected disabled error, got run=%q err=%v", runID, err)
	}

	scheduled, _ := st.UpsertJob(models.BackupJob{Name: "Scheduled", Type: models.JobIngest, Enabled: true, DestinationIDs: []string{dest.ID}, Schedule: "0 2 * * *"})
	_, _, err = New(st, t.TempDir()).StartIngest(scheduled.ID, "", "x.dat", writeStaged(t, t.TempDir(), "x"), "k")
	if !errors.Is(err, ErrIngestInvalid) {
		t.Fatalf("expected invalid error for schedule, got %v", err)
	}

	job, _ := st.UpsertJob(models.BackupJob{Name: "Enc", Type: models.JobIngest, Enabled: true, DestinationIDs: []string{dest.ID}, Encrypt: true, EncryptKey: "secret"})
	fp := &fakeProvider{block: make(chan struct{}), started: make(chan struct{})}
	sched := New(st, t.TempDir())
	sched.newProvider = func(models.Destination) (storage.Provider, error) { return fp, nil }

	staged := writeStaged(t, sched.TmpDir(), "enc-data")
	runEnc, dup, err := sched.StartIngest(job.ID, "t/1", "startrun.dat", staged, "enc-1")
	if err != nil || dup {
		t.Fatalf("start err=%v dup=%v", err, dup)
	}
	select {
	case <-fp.started:
	case <-time.After(2 * time.Second):
		t.Fatal("upload did not start")
	}
	busyPath := writeStaged(t, sched.TmpDir(), "busy")
	_, _, busyErr := sched.StartIngest(job.ID, "t/1", "startrun.dat", busyPath, "enc-2")
	if !errors.Is(busyErr, ErrIngestBusy) {
		t.Fatalf("expected busy error, got %v", busyErr)
	}
	if _, statErr := os.Stat(busyPath); !os.IsNotExist(statErr) {
		t.Fatalf("busy staged file should be removed")
	}
	close(fp.block)
	run := waitRun(t, st, runEnc)
	if !run.Encrypted || !strings.HasSuffix(run.Filename, ".enc") {
		t.Fatalf("expected encrypted run, got %+v", run)
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.uploads) != 1 || !strings.HasPrefix(string(fp.uploads[0].data), "GBENC1") {
		t.Fatalf("expected encrypted upload payload")
	}
}
