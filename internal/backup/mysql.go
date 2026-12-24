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
func DumpMySQL(ctx context.Context, jobName string, cfg *models.MySQLConfig, outDir string, ts string) (string, string, int64, error) {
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

	excluded, err := parseExcludedDataTables(cfg)
	if err != nil {
		return "", "", 0, err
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
	for _, tbl := range excluded {
		args = append(args, "--ignore-table="+tbl.DB+"."+tbl.Table)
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

	ts = resolveBackupTimestamp(ts)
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

	if waitErr := cmd.Wait(); waitErr != nil {
		_ = gzWriter.Close()
		_ = os.Remove(fullPath)
		stderrStr := strings.TrimSpace(stderrBuf.String())
		if stderrStr != "" {
			return "", "", 0, fmt.Errorf("mysqldump error: %v (%s)", waitErr, stderrStr)
		}
		return "", "", 0, fmt.Errorf("mysqldump error: %w", waitErr)
	}

	// Append schema-only dumps for tables whose data was excluded above.
	for _, tbl := range excluded {
		if _, wErr := gzWriter.Write([]byte("\n")); wErr != nil {
			_ = gzWriter.Close()
			_ = os.Remove(fullPath)
			return "", "", 0, wErr
		}
		if dumpErr := appendTableSchema(ctx, binPath, cfg, tbl, gzWriter); dumpErr != nil {
			_ = gzWriter.Close()
			_ = os.Remove(fullPath)
			return "", "", 0, dumpErr
		}
	}

	if closeErr := gzWriter.Close(); closeErr != nil {
		_ = os.Remove(fullPath)
		return "", "", 0, closeErr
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

type excludedTable struct {
	DB    string
	Table string
}

// parseExcludedDataTables resolves "table" or "db.table" entries into qualified table names.
func parseExcludedDataTables(cfg *models.MySQLConfig) ([]excludedTable, error) {
	if cfg == nil || len(cfg.ExcludeDataTables) == 0 {
		return nil, nil
	}
	singleDB := ""
	if dbSpec := strings.TrimSpace(cfg.Database); dbSpec != "" && dbSpec != "*" && !strings.Contains(dbSpec, ",") {
		singleDB = dbSpec
	}

	var out []excludedTable
	seen := make(map[string]bool)
	for _, raw := range cfg.ExcludeDataTables {
		entries := strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
		})
		for _, entry := range entries {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			var db, tbl string
			if i := strings.Index(entry, "."); i >= 0 {
				db, tbl = entry[:i], entry[i+1:]
			} else if singleDB != "" {
				db, tbl = singleDB, entry
			} else {
				return nil, fmt.Errorf("tabel %q: tulis format nama_db.nama_tabel (atau isi satu nama database di kolom Database)", entry)
			}
			if !validMySQLIdent(db) || !validMySQLIdent(tbl) {
				return nil, fmt.Errorf("nama tabel/database tidak valid: %q (hanya huruf, angka, _ dan $)", entry)
			}
			key := db + "." + tbl
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, excludedTable{DB: db, Table: tbl})
		}
	}
	return out, nil
}

func validMySQLIdent(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '$' {
			continue
		}
		return false
	}
	return true
}

// appendTableSchema dumps only the CREATE TABLE (and triggers if enabled) for one table.
func appendTableSchema(ctx context.Context, binPath string, cfg *models.MySQLConfig, tbl excludedTable, w io.Writer) error {
	args := []string{
		"-h", cfg.Host,
		"-P", strconv.Itoa(cfg.Port),
		"-u", cfg.User,
		"--no-data",
	}
	if cfg.Triggers {
		args = append(args, "--triggers")
	} else {
		args = append(args, "--skip-triggers")
	}
	args = append(args, tbl.DB, tbl.Table)

	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Env = append(os.Environ(), "MYSQL_PWD="+cfg.Password)
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("gagal dump struktur tabel %s.%s: %v (%s)", tbl.DB, tbl.Table, err, msg)
		}
		return fmt.Errorf("gagal dump struktur tabel %s.%s: %w", tbl.DB, tbl.Table, err)
	}
	return nil
}

// MySQLTableInfo describes a base table found on a MySQL server.
type MySQLTableInfo struct {
	Database  string `json:"database"`
	Table     string `json:"table"`
	Rows      int64  `json:"rows"`
	SizeBytes int64  `json:"size_bytes"`
}

// ListMySQLTables lists base tables (with approximate rows/size) visible to the configured user.
func ListMySQLTables(ctx context.Context, cfg *models.MySQLConfig) ([]MySQLTableInfo, error) {
	if cfg == nil {
		return nil, fmt.Errorf("konfigurasi MySQL kosong")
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
		return nil, fmt.Errorf("user MySQL wajib diisi")
	}

	binPath, err := exec.LookPath("mysql")
	if err != nil {
		if alt, err2 := exec.LookPath("mariadb"); err2 == nil {
			binPath = alt
		} else {
			return nil, fmt.Errorf("mysql / mariadb client tidak ditemukan di PATH")
		}
	}

	schemaWhere, err := mysqlSchemaFilter(cfg.Database)
	if err != nil {
		return nil, err
	}
	query := "SELECT table_schema, table_name, COALESCE(table_rows, 0), COALESCE(data_length, 0) " +
		"FROM information_schema.tables WHERE table_type = 'BASE TABLE' " + schemaWhere +
		" ORDER BY table_schema, table_name;"

	args := []string{
		"-h", host,
		"-P", strconv.Itoa(port),
		"-u", cfg.User,
		"--connect-timeout=10",
		"-N", "-B",
		"-e", query,
	}
	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Env = append(os.Environ(), "MYSQL_PWD="+cfg.Password)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("gagal memindai tabel MySQL: %s", msg)
		}
		return nil, fmt.Errorf("gagal memindai tabel MySQL: %w", err)
	}

	var tables []MySQLTableInfo
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 4 {
			continue
		}
		rows, _ := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
		size, _ := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 64)
		tables = append(tables, MySQLTableInfo{
			Database:  parts[0],
			Table:     parts[1],
			Rows:      rows,
			SizeBytes: size,
		})
	}
	return tables, nil
}

func mysqlSchemaFilter(database string) (string, error) {
	var dbs []string
	for _, part := range strings.Split(database, ",") {
		part = strings.TrimSpace(part)
		if part == "" || part == "*" {
			continue
		}
		if !validMySQLIdent(part) {
			return "", fmt.Errorf("nama database tidak valid: %q", part)
		}
		dbs = append(dbs, part)
	}
	if len(dbs) == 0 {
		return "AND table_schema NOT IN ('information_schema','mysql','performance_schema','sys')", nil
	}
	quoted := make([]string, 0, len(dbs))
	for _, db := range dbs {
		quoted = append(quoted, "'"+db+"'")
	}
	return "AND table_schema IN (" + strings.Join(quoted, ",") + ")", nil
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
