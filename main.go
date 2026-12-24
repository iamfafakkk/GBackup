package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gobackup-web/internal/backup"
	"gobackup-web/internal/scheduler"
	"gobackup-web/internal/store"
	"gobackup-web/internal/web"
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func loadDotEnv(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		if key != "" && os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}
}

func loadOrCreateSessionSecret(dataDir string) []byte {
	if env := strings.TrimSpace(os.Getenv("SESSION_SECRET")); env != "" {
		return []byte(env)
	}
	secretFile := filepath.Join(dataDir, ".session_secret")
	if raw, err := os.ReadFile(secretFile); err == nil && len(strings.TrimSpace(string(raw))) >= 32 {
		return []byte(strings.TrimSpace(string(raw)))
	}
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	secret := hex.EncodeToString(buf)
	_ = os.MkdirAll(dataDir, 0o755)
	if err := os.WriteFile(secretFile, []byte(secret), 0o600); err != nil {
		log.Printf("[warn] gagal menyimpan session secret ke %s: %v", secretFile, err)
	}
	return []byte(secret)
}

func main() {
	loadDotEnv(".env")

	addr := envOr("APP_ADDR", ":8080")
	dataDir := envOr("DATA_DIR", "./data")
	tmpDir := envOr("TMP_DIR", filepath.Join(dataDir, "tmp"))

	if removed, err := backup.CleanupStaleTemp(tmpDir); err != nil {
		log.Printf("[startup] peringatan cleanup TMP_DIR (%s): %v", tmpDir, err)
	} else if removed > 0 {
		log.Printf("[startup] membersihkan %d file sementara yatim di %s", removed, tmpDir)
	}

	st, err := store.New(filepath.Join(dataDir, "gobackup.db"))
	if err != nil {
		log.Fatalf("gagal membuka database SQLite: %v", err)
	}
	defer st.Close()

	authCfg := web.AuthConfig{
		Secret: loadOrCreateSessionSecret(dataDir),
	}

	sched := scheduler.New(st, tmpDir)
	sched.Start()

	srv := web.NewServer(st, sched, authCfg)
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Printf("GoBackup Web aktif di http://localhost%s (db=sqlite, setup_required=%v)", addr, !st.HasAdmin())
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	log.Println("Menghentikan scheduler dan server...")
	sched.Stop()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("server shutdown error: %v", err)
	}
}
