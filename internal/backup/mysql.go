package backup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/pgzip"

	"gobackup-web/internal/models"
)

// SanitizeName turns a job name into a safe filename slug.
func SanitizeName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '.' || r == '/' {
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "backup"
	}
	return res
}

// DumpMySQL runs mysqldump, streams output through parallel pgzip, and writes to outDir.
// Returns full local file path, remote filename, size in bytes, and any error.
func DumpMySQL(ctx context.Context, jobName string, cfg *models.MySQLConfig, outDir string) (string, string, int64, error) {
	if cfg == nil {
		return "", "", 0, fmt.Errorf("konfigurasi MySQL kosong")
	}
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1"
	}
	if cfg.Port <= 0 {
		cfg.Port = 3306
	}
	if cfg.User == "" {
		return "", "", 0, fmt.Errorf("user MySQL wajib diisi")
	}

	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", "", 0, err
	}

	binPath, err := exec.LookPath("mysqldump")
	if err != nil {
		// Fallback to mariadb-dump if present
		if alt, err2 := exec.LookPath("mariadb-dump"); err2 == nil {
			binPath = alt
		} else {
			return "", "", 0, fmt.Errorf("mysqldump / mariadb-dump tidak ditemukan di PATH")
		}
	}

	args := []string{
		"-h", cfg.Host,
		"-P", strconv.Itoa(cfg.Port),
		"-u", cfg.User,
		"--quick",
		"--skip-lock-tables=false",
	}
	if cfg.SingleTransaction {
		args = append(args, "--single-transaction")
		// Remove skip-lock-tables override so single-transaction is clean
		args = removeArg(args, "--skip-lock-tables=false")
	}
	if cfg.Routines {
		args = append(args, "--routines")
	}
	if cfg.Triggers {
		args = append(args, "--triggers")
	}
	if cfg.Events {
		args = append(args, "--events")
	}
	if strings.TrimSpace(cfg.ExtraArgs) != "" {
		args = append(args, strings.Fields(cfg.ExtraArgs)...)
	}

	dbTarget := strings.TrimSpace(cfg.Database)
	if dbTarget == "" || dbTarget == "*" {
		args = append(args, "--all-databases")
	} else {
		// Support comma-separated multiple databases
		parts := strings.Split(dbTarget, ",")
		var dbs []string
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				dbs = append(dbs, p)
			}
		}
		if len(dbs) == 1 {
			args = append(args, dbs[0])
		} else {
			args = append(args, "--databases")
			args = append(args, dbs...)
		}
	}

	ts := time.Now().Format("20060102-150405")
	filename := fmt.Sprintf("%s-mysql-%s.sql.gz", SanitizeName(jobName), ts)
	fullPath := filepath.Join(outDir, filename)

	outFile, err := os.Create(fullPath)
	if err != nil {
		return "", "", 0, err
	}
	defer outFile.Close()

	gzWriter := pgzip.NewWriter(outFile)

	cmd := exec.CommandContext(ctx, binPath, args...)
	// Pass password via MYSQL_PWD so it is never visible in process args
	cmd.Env = append(os.Environ(), "MYSQL_PWD="+cfg.Password)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = gzWriter.Close()
		_ = os.Remove(fullPath)
		return "", "", 0, err
	}

	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		_ = gzWriter.Close()
		_ = os.Remove(fullPath)
		return "", "", 0, fmt.Errorf("gagal menjalankan %s: %w", filepath.Base(binPath), err)
	}

	if _, copyErr := io.Copy(gzWriter, stdout); copyErr != nil {
		_ = gzWriter.Close()
		_ = cmd.Wait()
		_ = os.Remove(fullPath)
		return "", "", 0, fmt.Errorf("gagal menulis stream dump: %w", copyErr)
	}

	if closeErr := gzWriter.Close(); closeErr != nil {
		_ = cmd.Wait()
		_ = os.Remove(fullPath)
		return "", "", 0, closeErr
	}

	if waitErr := cmd.Wait(); waitErr != nil {
		_ = os.Remove(fullPath)
		stderrStr := strings.TrimSpace(stderrBuf.String())
		if stderrStr != "" {
			return "", "", 0, fmt.Errorf("mysqldump error: %v (%s)", waitErr, stderrStr)
		}
		return "", "", 0, fmt.Errorf("mysqldump error: %w", waitErr)
	}

	if err := outFile.Sync(); err != nil {
		return "", "", 0, err
	}
	fi, err := outFile.Stat()
	if err != nil {
		return "", "", 0, err
	}
	return fullPath, filename, fi.Size(), nil
}

func removeArg(args []string, target string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if a != target {
			out = append(out, a)
		}
	}
	return out
}

// TestMySQL verifies MySQL connectivity and credentials using mysql/mariadb CLI.
func TestMySQL(ctx context.Context, cfg *models.MySQLConfig) error {
	if cfg == nil {
		return fmt.Errorf("konfigurasi MySQL kosong")
	}
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	port := cfg.Port
	if port <= 0 {
		port = 3306
	}
	if strings.TrimSpace(cfg.User) == "" {
		return fmt.Errorf("user MySQL wajib diisi")
	}

	binPath, err := exec.LookPath("mysql")
	if err != nil {
		if alt, err2 := exec.LookPath("mariadb"); err2 == nil {
			binPath = alt
		} else {
			return fmt.Errorf("mysql / mariadb client tidak ditemukan di PATH")
		}
	}

	args := []string{
		"-h", host,
		"-P", strconv.Itoa(port),
		"-u", cfg.User,
		"--connect-timeout=10",
		"-e", "SELECT 1;",
	}
	if db := strings.TrimSpace(cfg.Database); db != "" && db != "*" && !strings.Contains(db, ",") {
		args = append(args, db)
	}

	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Env = append(os.Environ(), "MYSQL_PWD="+cfg.Password)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("gagal koneksi MySQL: %s", msg)
		}
		return fmt.Errorf("gagal koneksi MySQL: %w", err)
	}
	return nil
}
