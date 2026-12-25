package web

import (
	"testing"

	"gbackup-web/internal/models"
)

func TestAnnotateRemoteFiles(t *testing.T) {
	jobs := []models.BackupJob{
		{ID: "job-db", Name: "db", Type: models.JobMySQL},
		{ID: "job-db-mysql", Name: "db-mysql", Type: models.JobMySQL},
		{ID: "job-website", Name: "Website", Type: models.JobFiles},
		{ID: "job-website-files", Name: "Website Files", Type: models.JobFiles},
		{ID: "job-router", Name: "Router Utama", Type: models.JobMikroTik},
		{ID: "job-ingest", Name: "GOLTKIT ZTE DSNET", Type: models.JobIngest},
	}
	files := []models.RemoteFile{
		{Name: "db-mysql-mysql-20261225-000000.sql.gz"},
		{Name: "db-mysql-20261225-010000.sql.gz"},
		{Name: "website-files-files-20261225-020000.tar.gz"},
		{Name: "website-files-20261225-020000.tar.gz"},
		{Name: "router-utama-mikrotik-20261225-030000.rsc.gz"},
		{Name: "goltkit-zte-dsnet-ingest-dsnet-1-596daad4-25-12-2026_23-05-34-9d6e07d2c4f05ab0-startrun.dat"},
		{Name: "old-job-mysql-20260101-000000.sql.gz"},
	}

	got := annotateRemoteFiles(files, jobs)
	want := []struct {
		id   string
		name string
		typ  models.JobType
	}{
		{"job-db-mysql", "db-mysql", models.JobMySQL},
		{"job-db", "db", models.JobMySQL},
		{"job-website-files", "Website Files", models.JobFiles},
		{"job-website", "Website", models.JobFiles},
		{"job-router", "Router Utama", models.JobMikroTik},
		{"job-ingest", "GOLTKIT ZTE DSNET", models.JobIngest},
		{"", "", ""},
	}

	if len(got) != len(want) {
		t.Fatalf("got %d files, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].JobID != w.id || got[i].JobName != w.name || got[i].JobType != w.typ {
			t.Errorf("file %q: got (%q, %q, %q), want (%q, %q, %q)",
				got[i].Name, got[i].JobID, got[i].JobName, got[i].JobType, w.id, w.name, w.typ)
		}
	}
	if files[0].JobID != "" {
		t.Fatal("annotateRemoteFiles mutated input slice")
	}
}
