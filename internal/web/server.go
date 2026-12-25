package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gbackup-web/internal/backup"
	"gbackup-web/internal/models"
	"gbackup-web/internal/notify"
	"gbackup-web/internal/scheduler"
	"gbackup-web/internal/storage"
	"gbackup-web/internal/store"
)

//go:embed templates/index.html gbackuplogo.png favicon.ico
var templateFS embed.FS

type Server struct {
	store     *store.Store
	scheduler *scheduler.Scheduler
	auth      AuthConfig
	limiter   *LoginLimiter
}

func NewServer(st *store.Store, sched *scheduler.Scheduler, auth AuthConfig) *Server {
	return &Server{
		store:     st,
		scheduler: sched,
		auth:      auth,
		limiter:   NewLoginLimiter(5, 5*time.Minute),
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /favicon.ico", handleFavicon)
	mux.HandleFunc("GET /gbackuplogo.png", handleLogo)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/setup", s.handleSetup)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	mux.HandleFunc("GET /api/dashboard", s.requireAuth(s.handleDashboard))

	mux.HandleFunc("GET /api/settings", s.requireAuth(s.handleGetSettings))
	mux.HandleFunc("PUT /api/settings", s.requireAuth(s.handleSaveSettings))
	mux.HandleFunc("POST /api/settings/test-notify", s.requireAuth(s.handleTestNotify))
	mux.HandleFunc("GET /api/settings/export-db", s.requireAuth(s.handleExportDB))

	mux.HandleFunc("GET /api/destinations", s.requireAuth(s.handleListDestinations))
	mux.HandleFunc("POST /api/destinations", s.requireAuth(s.handleSaveDestination))
	mux.HandleFunc("PUT /api/destinations/{id}", s.requireAuth(s.handleSaveDestination))
	mux.HandleFunc("DELETE /api/destinations/{id}", s.requireAuth(s.handleDeleteDestination))
	mux.HandleFunc("POST /api/destinations/{id}/test", s.requireAuth(s.handleTestDestination))
	mux.HandleFunc("GET /api/destinations/{id}/files", s.requireAuth(s.handleListDestinationFiles))
	mux.HandleFunc("GET /api/destinations/{id}/download", s.requireAuth(s.handleDownloadDestinationFile))
	mux.HandleFunc("DELETE /api/destinations/{id}/file", s.requireAuth(s.handleDeleteDestinationFile))
	mux.HandleFunc("GET /api/oauth/gdrive/start", s.requireAuth(s.handleGDriveOAuthStart))
	mux.HandleFunc("GET /api/oauth/gdrive/callback", s.requireAuth(s.handleGDriveOAuthCallback))
	mux.HandleFunc("POST /api/destinations/{id}/gdrive-disconnect", s.requireAuth(s.handleGDriveOAuthDisconnect))

	mux.HandleFunc("GET /api/jobs", s.requireAuth(s.handleListJobs))
	mux.HandleFunc("POST /api/jobs", s.requireAuth(s.handleSaveJob))
	mux.HandleFunc("PUT /api/jobs/{id}", s.requireAuth(s.handleSaveJob))
	mux.HandleFunc("DELETE /api/jobs/{id}", s.requireAuth(s.handleDeleteJob))
	mux.HandleFunc("POST /api/jobs/{id}/run", s.requireAuth(s.handleRunJob))
	mux.HandleFunc("POST /api/jobs/{id}/ingest-token", s.requireAuth(s.handleIngestToken))
	mux.HandleFunc("POST /api/jobs/test-mysql", s.requireAuth(s.handleTestMySQL))
	mux.HandleFunc("POST /api/jobs/scan-mysql-tables", s.requireAuth(s.handleScanMySQLTables))
	mux.HandleFunc("POST /api/jobs/test-sftp", s.requireAuth(s.handleTestSFTP))
	mux.HandleFunc("POST /api/jobs/test-mikrotik", s.requireAuth(s.handleTestMikroTik))

	mux.HandleFunc("POST /api/ingest/{jobID}", s.handleIngest)

	mux.HandleFunc("GET /api/runs", s.requireAuth(s.handleListRuns))
	mux.HandleFunc("GET /api/runs/{id}/stream", s.requireAuth(s.handleRunStream))

	return mux
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.store.HasAdmin() {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "setup_required"})
			return
		}
		if _, ok := s.auth.ValidRequest(r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"db": "sqlite",
	})
}

func handleFavicon(w http.ResponseWriter, r *http.Request) {
	serveEmbeddedImage(w, "favicon.ico", "image/x-icon")
}

func handleLogo(w http.ResponseWriter, r *http.Request) {
	serveEmbeddedImage(w, "gbackuplogo.png", "image/png")
}

func serveEmbeddedImage(w http.ResponseWriter, name, contentType string) {
	b, err := templateFS.ReadFile(name)
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(b)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	b, err := templateFS.ReadFile("templates/index.html")
	if err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	needsSetup := !s.store.HasAdmin()
	user, ok := s.auth.ValidRequest(r)
	if needsSetup {
		ok = false
		user = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup":   needsSetup,
		"authenticated": ok,
		"user":          user,
	})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if s.store.HasAdmin() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "akun admin sudah dibuat sebelumnya"})
		return
	}
	var req struct {
		Username        string `json:"username"`
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload tidak valid"})
		return
	}
	username := strings.TrimSpace(req.Username)
	if len(username) < 3 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username minimal 3 karakter"})
		return
	}
	if len(req.Password) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password minimal 8 karakter"})
		return
	}
	if req.ConfirmPassword != "" && req.Password != req.ConfirmPassword {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "konfirmasi password tidak cocok"})
		return
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal hash password"})
		return
	}
	if err := s.store.CreateInitialAdmin(username, hash); err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	s.setSessionCookie(w, r, username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": username})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.store.HasAdmin() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "silakan buat akun admin pertama terlebih dahulu"})
		return
	}
	ip := clientIP(r)
	if !s.limiter.Allow(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "terlalu banyak percobaan login gagal. Coba lagi dalam 5 menit."})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload tidak valid"})
		return
	}
	username, hash, ok := s.store.GetUserByUsername(strings.TrimSpace(req.Username))
	if !ok || !CheckPassword(hash, req.Password) {
		s.limiter.RecordFailure(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "username atau password salah"})
		return
	}
	s.limiter.Reset(ip)
	s.setSessionCookie(w, r, username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "user": username})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, username string) {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    s.auth.SignSession(username),
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   7 * 24 * 3600,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	jobs := s.store.ListJobs()
	dests := s.store.ListDestinations()
	runs := s.store.ListRuns(100)

	var okRuns, failRuns int
	var totalBytes int64
	for _, run := range runs {
		if run.Status == "success" {
			okRuns++
			totalBytes += run.SizeBytes
		} else if run.Status == "failed" || run.Status == "partial" {
			failRuns++
		}
	}

	activeJobs := 0
	for i := range jobs {
		jobs[i] = jobs[i].Sanitized()
		jobs[i].NextRun = s.scheduler.NextRun(jobs[i].ID)
		jobs[i].IsRunning = s.scheduler.IsRunning(jobs[i].ID)
		if jobs[i].Enabled {
			activeJobs++
		}
	}

	recent := runs
	if len(recent) > 10 {
		recent = recent[:10]
	}

	freeMB, _ := backup.FreeDiskMB(s.scheduler.TmpDir())

	writeJSON(w, http.StatusOK, map[string]any{
		"total_jobs":         len(jobs),
		"active_jobs":        activeJobs,
		"total_destinations": len(dests),
		"success_runs":       okRuns,
		"failed_runs":        failRuns,
		"total_bytes":        totalBytes,
		"free_disk_mb":       freeMB,
		"jobs":               jobs,
		"recent_runs":        recent,
	})
}

// Settings & Notifications

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.GetSettings().Sanitized())
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var st models.AppSettings
	if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}
	if st.BackupTimestampFormat == "" {
		st.BackupTimestampFormat = backup.DefaultTimestampFormat
	}
	if st.BackupTimezone == "" {
		st.BackupTimezone = backup.DefaultTimezone
	}
	if err := backup.ValidateTimestampFormat(st.BackupTimestampFormat); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format timestamp tidak valid: " + err.Error()})
		return
	}
	if err := backup.ValidateTimezone(st.BackupTimezone); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "timezone tidak valid: " + err.Error()})
		return
	}
	saved, err := s.store.SaveSettings(st)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved.Sanitized())
}

func (s *Server) handleTestNotify(w http.ResponseWriter, r *http.Request) {
	cur := s.store.GetSettings().Notifications
	var override models.NotificationSettings
	if err := json.NewDecoder(r.Body).Decode(&override); err == nil {
		if override.TelegramToken != "" && override.TelegramToken != "********" {
			cur.TelegramToken = override.TelegramToken
		}
		if override.TelegramChatID != "" {
			cur.TelegramChatID = override.TelegramChatID
		}
		if override.WebhookURL != "" {
			cur.WebhookURL = override.WebhookURL
		}
		if override.WebhookSecret != "" && override.WebhookSecret != "********" {
			cur.WebhookSecret = override.WebhookSecret
		}
	}
	cur.Enabled = true
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := notify.Send(ctx, cur, "[GBackup] Test Notifikasi", "Integrasi notifikasi berhasil terhubung.", "test"); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Notifikasi test terkirim!"})
}

func (s *Server) handleExportDB(w http.ResponseWriter, r *http.Request) {
	filename := fmt.Sprintf("gbackup-db-%s.db", time.Now().Format("20060102-150405"))
	snapPath := filepath.Join(s.scheduler.TmpDir(), filename+".tmp")
	if err := s.store.SnapshotTo(snapPath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "gagal membuat snapshot DB: " + err.Error()})
		return
	}
	defer os.Remove(snapPath)

	f, err := os.Open(snapPath)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	defer f.Close()

	fi, _ := f.Stat()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	if fi != nil {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	_, _ = io.Copy(w, f)
}

// Destinations

func (s *Server) handleListDestinations(w http.ResponseWriter, r *http.Request) {
	dests := s.store.ListDestinations()
	out := make([]models.Destination, len(dests))
	for i, d := range dests {
		out[i] = d.Sanitized()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSaveDestination(w http.ResponseWriter, r *http.Request) {
	var d models.Destination
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}
	if id := r.PathValue("id"); id != "" {
		d.ID = id
	}
	d.Name = strings.TrimSpace(d.Name)
	if d.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nama destinasi wajib diisi"})
		return
	}
	saved, err := s.store.UpsertDestination(d)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved.Sanitized())
}

func (s *Server) handleDeleteDestination(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteDestination(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.scheduler.Reload()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestDestination(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d, ok := s.store.GetDestination(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "destinasi tidak ditemukan"})
		return
	}
	prov, err := storage.NewProvider(d)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := prov.Test(ctx); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Koneksi berhasil!"})
}

func (s *Server) handleListDestinationFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d, ok := s.store.GetDestination(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "destinasi tidak ditemukan"})
		return
	}
	prov, err := storage.NewProvider(d)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	prefix := strings.TrimSpace(r.URL.Query().Get("prefix"))
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	files, err := prov.List(ctx, prefix)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	files = annotateRemoteFiles(files, s.store.ListJobs())
	if files == nil {
		files = []models.RemoteFile{}
	}
	writeJSON(w, http.StatusOK, files)
}

func (s *Server) handleDownloadDestinationFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		http.Error(w, "parameter key wajib diisi", http.StatusBadRequest)
		return
	}
	d, ok := s.store.GetDestination(id)
	if !ok {
		http.Error(w, "destinasi tidak ditemukan", http.StatusNotFound)
		return
	}
	prov, err := storage.NewProvider(d)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	body, name, size, err := prov.Open(r.Context(), key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer body.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(name, `"`, "")))
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	_, _ = io.Copy(w, body)
}

func (s *Server) handleDeleteDestinationFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "parameter key wajib diisi"})
		return
	}
	d, ok := s.store.GetDestination(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "destinasi tidak ditemukan"})
		return
	}
	prov, err := storage.NewProvider(d)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := prov.Delete(ctx, key); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Jobs

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	jobs := s.store.ListJobs()
	out := make([]models.BackupJob, len(jobs))
	for i, j := range jobs {
		c := j.Sanitized()
		c.NextRun = s.scheduler.NextRun(j.ID)
		c.IsRunning = s.scheduler.IsRunning(j.ID)
		c.HasIngestToken = j.Type == models.JobIngest && s.store.HasIngestToken(j.ID)
		out[i] = c
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSaveJob(w http.ResponseWriter, r *http.Request) {
	var j models.BackupJob
	if err := json.NewDecoder(r.Body).Decode(&j); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format JSON tidak valid"})
		return
	}
	if id := r.PathValue("id"); id != "" {
		j.ID = id
	}
	j.Name = strings.TrimSpace(j.Name)
	j.Schedule = strings.TrimSpace(j.Schedule)
	if j.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nama job wajib diisi"})
		return
	}
	if j.Type != models.JobMySQL && j.Type != models.JobFiles && j.Type != models.JobMikroTik && j.Type != models.JobIngest {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tipe job harus mysql, files, mikrotik, atau ingest"})
		return
	}
	if j.Type == models.JobIngest {
		if j.Schedule != "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "job ingest tidak memakai jadwal"})
			return
		}
		if len(j.DestinationIDs) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pilih minimal satu destinasi untuk job ingest"})
			return
		}
	}
	if j.Schedule != "" {
		if err := scheduler.ValidateSchedule(j.Schedule); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format cron tidak valid: " + err.Error()})
			return
		}
	}
	if j.Encrypt {
		hasExistingKey := false
		if j.ID != "" {
			if cur, ok := s.store.GetJob(j.ID); ok && cur.EncryptKey != "" {
				hasExistingKey = true
			}
		}
		if (j.EncryptKey == "" || j.EncryptKey == "********") && !hasExistingKey {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "passphrase enkripsi wajib diisi jika enkripsi aktif"})
			return
		}
	}
	if j.Type == models.JobMySQL && j.MySQL == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "konfigurasi MySQL wajib diisi"})
		return
	}
	if j.Type == models.JobFiles {
		if j.Files == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "konfigurasi file wajib diisi"})
			return
		}
		if strings.EqualFold(j.Files.SourceMode, "sftp") {
			if j.Files.SFTP == nil || strings.TrimSpace(j.Files.SFTP.Host) == "" || strings.TrimSpace(j.Files.SFTP.User) == "" || strings.TrimSpace(j.Files.SFTP.RemotePath) == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "host, user, dan remote path SFTP wajib diisi"})
				return
			}
		} else if strings.TrimSpace(j.Files.SourcePath) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "source path lokal wajib diisi"})
			return
		}
	}
	if j.Type == models.JobMikroTik {
		if j.MikroTik == nil || strings.TrimSpace(j.MikroTik.Host) == "" || strings.TrimSpace(j.MikroTik.User) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "host dan user MikroTik wajib diisi"})
			return
		}
	}

	saved, err := s.store.UpsertJob(j)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.scheduler.Reload()
	out := saved.Sanitized()
	out.NextRun = s.scheduler.NextRun(saved.ID)
	out.HasIngestToken = saved.Type == models.JobIngest && s.store.HasIngestToken(saved.ID)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleTestMySQL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobID string             `json:"job_id"`
		MySQL models.MySQLConfig `json:"mysql"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "payload tidak valid"})
		return
	}
	if req.JobID != "" && (req.MySQL.Password == "" || req.MySQL.Password == "********") {
		if cur, ok := s.store.GetJob(req.JobID); ok && cur.MySQL != nil {
			req.MySQL.Password = cur.MySQL.Password
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := backup.TestMySQL(ctx, &req.MySQL); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Koneksi MySQL berhasil!"})
}

func (s *Server) handleScanMySQLTables(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobID string             `json:"job_id"`
		MySQL models.MySQLConfig `json:"mysql"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "payload tidak valid"})
		return
	}
	if req.JobID != "" && (req.MySQL.Password == "" || req.MySQL.Password == "********") {
		if cur, ok := s.store.GetJob(req.JobID); ok && cur.MySQL != nil {
			req.MySQL.Password = cur.MySQL.Password
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	tables, err := backup.ListMySQLTables(ctx, &req.MySQL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if tables == nil {
		tables = []backup.MySQLTableInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tables": tables})
}

func (s *Server) handleTestSFTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobID string            `json:"job_id"`
		SFTP  models.SFTPConfig `json:"sftp"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "payload tidak valid"})
		return
	}
	if req.JobID != "" {
		if cur, ok := s.store.GetJob(req.JobID); ok && cur.Files != nil && cur.Files.SFTP != nil {
			if req.SFTP.Password == "" || req.SFTP.Password == "********" {
				req.SFTP.Password = cur.Files.SFTP.Password
			}
			if req.SFTP.PrivateKey == "" || req.SFTP.PrivateKey == "********" {
				req.SFTP.PrivateKey = cur.Files.SFTP.PrivateKey
			}
			if req.SFTP.KeyPassphrase == "" || req.SFTP.KeyPassphrase == "********" {
				req.SFTP.KeyPassphrase = cur.Files.SFTP.KeyPassphrase
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := backup.TestSFTP(ctx, &req.SFTP); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Koneksi SFTP/SSH berhasil!"})
}

func (s *Server) handleTestMikroTik(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobID    string                `json:"job_id"`
		MikroTik models.MikroTikConfig `json:"mikrotik"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "payload tidak valid"})
		return
	}
	if req.JobID != "" {
		if cur, ok := s.store.GetJob(req.JobID); ok && cur.MikroTik != nil {
			if req.MikroTik.Password == "" || req.MikroTik.Password == "********" {
				req.MikroTik.Password = cur.MikroTik.Password
			}
			if req.MikroTik.PrivateKey == "" || req.MikroTik.PrivateKey == "********" {
				req.MikroTik.PrivateKey = cur.MikroTik.PrivateKey
			}
			if req.MikroTik.KeyPassphrase == "" || req.MikroTik.KeyPassphrase == "********" {
				req.MikroTik.KeyPassphrase = cur.MikroTik.KeyPassphrase
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := backup.TestMikroTik(ctx, &req.MikroTik); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Koneksi MikroTik berhasil!"})
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteJob(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	s.scheduler.Reload()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRunJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, ok := s.store.GetJob(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "job tidak ditemukan"})
		return
	}
	if job.Type == models.JobIngest {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "job ingest menerima file lewat endpoint /api/ingest/{id}"})
		return
	}
	if s.scheduler.IsRunning(id) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "job sedang berjalan"})
		return
	}
	go s.scheduler.RunJob(id, "manual")
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "message": "Backup dimulai di background"})
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	writeJSON(w, http.StatusOK, s.store.ListRuns(limit))
}

func (s *Server) handleRunStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming tidak didukung", http.StatusInternalServerError)
		return
	}
	runID := r.PathValue("id")

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeEvent := func(event string, payload any) bool {
		b, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	sub, live := s.scheduler.SubscribeRun(runID)
	if !live {
		var found *models.BackupRun
		for _, rr := range s.store.ListRuns(500) {
			if rr.ID == runID {
				cp := rr
				found = &cp
				break
			}
		}
		if found == nil {
			writeEvent("error", map[string]string{"error": "run tidak ditemukan"})
			return
		}
		for _, line := range strings.Split(found.Log, "\n") {
			if line == "" {
				continue
			}
			if !writeEvent("log", line) {
				return
			}
		}
		writeEvent("done", found)
		return
	}
	defer s.scheduler.UnsubscribeRun(sub)

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		lines, final, done := sub.Next()
		for _, line := range lines {
			if !writeEvent("log", line) {
				return
			}
		}
		if done {
			writeEvent("done", final)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-sub.Wake:
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
