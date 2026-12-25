package web

import (
	"sort"
	"strings"

	"gbackup-web/internal/backup"
	"gbackup-web/internal/models"
)

type jobFileMatcher struct {
	prefix string
	job    models.BackupJob
}

// annotateRemoteFiles maps archive filenames back to their owning job using the
// deterministic filename prefix written by the scheduler.
func annotateRemoteFiles(files []models.RemoteFile, jobs []models.BackupJob) []models.RemoteFile {
	if len(files) == 0 || len(jobs) == 0 {
		return files
	}

	matchers := make([]jobFileMatcher, 0, len(jobs))
	for _, job := range jobs {
		if strings.TrimSpace(string(job.Type)) == "" {
			continue
		}
		prefix := backup.SanitizeName(job.Name) + "-" + string(job.Type) + "-"
		matchers = append(matchers, jobFileMatcher{prefix: prefix, job: job})
	}
	sort.Slice(matchers, func(i, j int) bool {
		if len(matchers[i].prefix) != len(matchers[j].prefix) {
			return len(matchers[i].prefix) > len(matchers[j].prefix)
		}
		return matchers[i].job.ID < matchers[j].job.ID
	})

	out := make([]models.RemoteFile, len(files))
	copy(out, files)
	for i := range out {
		for _, m := range matchers {
			if strings.HasPrefix(out[i].Name, m.prefix) {
				out[i].JobID = m.job.ID
				out[i].JobName = m.job.Name
				out[i].JobType = m.job.Type
				break
			}
		}
	}
	return out
}
