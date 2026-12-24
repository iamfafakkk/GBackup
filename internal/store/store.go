package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"

	"gbackup-web/internal/models"
)

const maxRunsHistory = 500

// Store provides persistent SQLite storage (pure-Go, CGO-free via modernc.org/sqlite).
type Store struct {
	db  *sql.DB
	box *secretBox
}

func New(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // Best practice for SQLite single-writer consistency

	masterKey := os.Getenv("MASTER_KEY")
	if masterKey == "" {
		masterKey = os.Getenv("SESSION_SECRET")
	}

	s := &Store{
		db:  db,
		box: newSecretBox(masterKey),
	}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS settings (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			payload TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS destinations (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			payload TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS jobs (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			payload TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS runs (
			id TEXT PRIMARY KEY,
			job_id TEXT NOT NULL,
			started_at TEXT NOT NULL,
			status TEXT NOT NULL,
			payload TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_runs_started_at ON runs(started_at DESC);`,
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS ingest_tokens (
			job_id TEXT PRIMARY KEY,
			token_hash TEXT NOT NULL,
			rotated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS ingest_requests (
			job_id TEXT NOT NULL,
			idem_key_hash TEXT NOT NULL,
			run_id TEXT NOT NULL,
			created_at TEXT NOT NULL,
			PRIMARY KEY (job_id, idem_key_hash)
		);`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			return fmt.Errorf("gagal migrasi SQLite: %w", err)
		}
	}

	// Ensure default settings row exists
	var cnt int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM settings WHERE id = 1`).Scan(&cnt); err != nil {
		return err
	}
	if cnt == 0 {
		def := models.AppSettings{MinFreeDiskMB: 500}
		b, _ := json.Marshal(def)
		_, err := s.db.Exec(
			`INSERT INTO settings (id, payload, updated_at) VALUES (1, ?, ?)`,
			string(b), time.Now().Format(time.RFC3339Nano),
		)
		return err
	}
	return nil
}

func NewID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Credential encryption helpers (at-rest in SQLite)

func (s *Store) encryptSettings(st models.AppSettings) models.AppSettings {
	st.Notifications.TelegramToken = s.box.encrypt(st.Notifications.TelegramToken)
	st.Notifications.WebhookSecret = s.box.encrypt(st.Notifications.WebhookSecret)
	return st
}

func (s *Store) decryptSettings(st models.AppSettings) models.AppSettings {
	st.Notifications.TelegramToken = s.box.decrypt(st.Notifications.TelegramToken)
	st.Notifications.WebhookSecret = s.box.decrypt(st.Notifications.WebhookSecret)
	return st
}

func (s *Store) encryptDest(d models.Destination) models.Destination {
	d.SecretKey = s.box.encrypt(d.SecretKey)
	d.ServiceAccountJSON = s.box.encrypt(d.ServiceAccountJSON)
	d.OAuthClientSecret = s.box.encrypt(d.OAuthClientSecret)
	d.OAuthRefreshToken = s.box.encrypt(d.OAuthRefreshToken)
	return d
}

func (s *Store) decryptDest(d models.Destination) models.Destination {
	d.SecretKey = s.box.decrypt(d.SecretKey)
	d.ServiceAccountJSON = s.box.decrypt(d.ServiceAccountJSON)
	d.OAuthClientSecret = s.box.decrypt(d.OAuthClientSecret)
	d.OAuthRefreshToken = s.box.decrypt(d.OAuthRefreshToken)
	return d
}

func (s *Store) encryptJob(j models.BackupJob) models.BackupJob {
	j.EncryptKey = s.box.encrypt(j.EncryptKey)
	if j.MySQL != nil {
		cp := *j.MySQL
		cp.Password = s.box.encrypt(cp.Password)
		j.MySQL = &cp
	}
	if j.Files != nil {
		fcp := *j.Files
		if fcp.SFTP != nil {
			scp := *fcp.SFTP
			scp.Password = s.box.encrypt(scp.Password)
			scp.PrivateKey = s.box.encrypt(scp.PrivateKey)
			scp.KeyPassphrase = s.box.encrypt(scp.KeyPassphrase)
			fcp.SFTP = &scp
		}
		j.Files = &fcp
	}
	if j.MikroTik != nil {
		mcp := *j.MikroTik
		mcp.Password = s.box.encrypt(mcp.Password)
		mcp.PrivateKey = s.box.encrypt(mcp.PrivateKey)
		mcp.KeyPassphrase = s.box.encrypt(mcp.KeyPassphrase)
		j.MikroTik = &mcp
	}
	return j
}

func (s *Store) decryptJob(j models.BackupJob) models.BackupJob {
	j.EncryptKey = s.box.decrypt(j.EncryptKey)
	if j.MySQL != nil {
		cp := *j.MySQL
		cp.Password = s.box.decrypt(cp.Password)
		j.MySQL = &cp
	}
	if j.Files != nil {
		fcp := *j.Files
		if fcp.SFTP != nil {
			scp := *fcp.SFTP
			scp.Password = s.box.decrypt(scp.Password)
			scp.PrivateKey = s.box.decrypt(scp.PrivateKey)
			scp.KeyPassphrase = s.box.decrypt(scp.KeyPassphrase)
			fcp.SFTP = &scp
		}
		j.Files = &fcp
	}
	if j.MikroTik != nil {
		mcp := *j.MikroTik
		mcp.Password = s.box.decrypt(mcp.Password)
		mcp.PrivateKey = s.box.decrypt(mcp.PrivateKey)
		mcp.KeyPassphrase = s.box.decrypt(mcp.KeyPassphrase)
		j.MikroTik = &mcp
	}
	return j
}

// Settings

func (s *Store) GetSettings() models.AppSettings {
	var raw string
	err := s.db.QueryRow(`SELECT payload FROM settings WHERE id = 1`).Scan(&raw)
	if err != nil {
		return models.AppSettings{MinFreeDiskMB: 500}
	}
	var st models.AppSettings
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return models.AppSettings{MinFreeDiskMB: 500}
	}
	return s.decryptSettings(st)
}

func (s *Store) SaveSettings(next models.AppSettings) (models.AppSettings, error) {
	cur := s.GetSettings()
	if next.Notifications.TelegramToken == "" || next.Notifications.TelegramToken == "********" {
		next.Notifications.TelegramToken = cur.Notifications.TelegramToken
	}
	if next.Notifications.WebhookSecret == "" || next.Notifications.WebhookSecret == "********" {
		next.Notifications.WebhookSecret = cur.Notifications.WebhookSecret
	}
	if next.MinFreeDiskMB < 0 {
		next.MinFreeDiskMB = 0
	}
	if next.BackupTimestampFormat == "" {
		next.BackupTimestampFormat = "YYYYMMDD-HHmmss"
	}
	if next.BackupTimezone == "" {
		next.BackupTimezone = "Asia/Jakarta"
	}
	stored := s.encryptSettings(next)
	b, err := json.Marshal(stored)
	if err != nil {
		return models.AppSettings{}, err
	}
	_, err = s.db.Exec(
		`INSERT INTO settings (id, payload, updated_at) VALUES (1, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`,
		string(b), time.Now().Format(time.RFC3339Nano),
	)
	return next, err
}

// Destinations CRUD

func (s *Store) ListDestinations() []models.Destination {
	rows, err := s.db.Query(`SELECT payload FROM destinations ORDER BY created_at ASC`)
	if err != nil {
		return []models.Destination{}
	}
	defer rows.Close()

	out := []models.Destination{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var d models.Destination
		if json.Unmarshal([]byte(raw), &d) == nil {
			out = append(out, s.decryptDest(d))
		}
	}
	return out
}

func (s *Store) GetDestination(id string) (models.Destination, bool) {
	var raw string
	err := s.db.QueryRow(`SELECT payload FROM destinations WHERE id = ?`, id).Scan(&raw)
	if err != nil {
		return models.Destination{}, false
	}
	var d models.Destination
	if json.Unmarshal([]byte(raw), &d) != nil {
		return models.Destination{}, false
	}
	return s.decryptDest(d), true
}

func (s *Store) UpsertDestination(d models.Destination) (models.Destination, error) {
	now := time.Now()
	if d.ID == "" {
		d.ID = NewID()
		d.CreatedAt = now
		d.UpdatedAt = now
	} else {
		cur, ok := s.GetDestination(d.ID)
		if !ok {
			return models.Destination{}, errors.New("destination not found")
		}
		if d.SecretKey == "" || d.SecretKey == "********" {
			d.SecretKey = cur.SecretKey
		}
		if d.ServiceAccountJSON == "" || d.ServiceAccountJSON == "********" {
			d.ServiceAccountJSON = cur.ServiceAccountJSON
		}
		if d.OAuthClientSecret == "" || d.OAuthClientSecret == "********" {
			d.OAuthClientSecret = cur.OAuthClientSecret
		}
		if d.OAuthRefreshToken == "" || d.OAuthRefreshToken == "********" {
			d.OAuthRefreshToken = cur.OAuthRefreshToken
		}
		d.CreatedAt = cur.CreatedAt
		d.UpdatedAt = now
	}
	stored := s.encryptDest(d)
	b, err := json.Marshal(stored)
	if err != nil {
		return models.Destination{}, err
	}
	_, err = s.db.Exec(
		`INSERT INTO destinations (id, name, type, payload, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, type=excluded.type, payload=excluded.payload, updated_at=excluded.updated_at`,
		d.ID, d.Name, string(d.Type), string(b),
		d.CreatedAt.Format(time.RFC3339Nano), d.UpdatedAt.Format(time.RFC3339Nano),
	)
	return d, err
}

func (s *Store) UpdateDestinationOAuth(id, refreshToken string) error {
	d, ok := s.GetDestination(id)
	if !ok {
		return errors.New("destination not found")
	}
	d.OAuthRefreshToken = refreshToken
	d.UpdatedAt = time.Now()
	stored := s.encryptDest(d)
	b, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE destinations SET payload = ?, updated_at = ? WHERE id = ?`,
		string(b), d.UpdatedAt.Format(time.RFC3339Nano), id)
	return err
}

func (s *Store) DeleteDestination(id string) error {
	res, err := s.db.Exec(`DELETE FROM destinations WHERE id = ?`, id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return errors.New("destination not found")
	}

	// Clean references from jobs
	for _, j := range s.ListJobs() {
		changed := false
		filtered := make([]string, 0, len(j.DestinationIDs))
		for _, did := range j.DestinationIDs {
			if did == id {
				changed = true
			} else {
				filtered = append(filtered, did)
			}
		}
		if changed {
			j.DestinationIDs = filtered
			_, _ = s.UpsertJob(j)
		}
	}
	return nil
}

// Jobs CRUD

func (s *Store) ListJobs() []models.BackupJob {
	rows, err := s.db.Query(`SELECT payload FROM jobs ORDER BY created_at ASC`)
	if err != nil {
		return []models.BackupJob{}
	}
	defer rows.Close()

	out := []models.BackupJob{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var j models.BackupJob
		if json.Unmarshal([]byte(raw), &j) == nil {
			out = append(out, s.decryptJob(j))
		}
	}
	return out
}

func (s *Store) GetJob(id string) (models.BackupJob, bool) {
	var raw string
	err := s.db.QueryRow(`SELECT payload FROM jobs WHERE id = ?`, id).Scan(&raw)
	if err != nil {
		return models.BackupJob{}, false
	}
	var j models.BackupJob
	if json.Unmarshal([]byte(raw), &j) != nil {
		return models.BackupJob{}, false
	}
	return s.decryptJob(j), true
}

func (s *Store) UpsertJob(j models.BackupJob) (models.BackupJob, error) {
	now := time.Now()
	if j.ID == "" {
		j.ID = NewID()
		j.CreatedAt = now
		j.UpdatedAt = now
	} else {
		cur, ok := s.GetJob(j.ID)
		if !ok {
			return models.BackupJob{}, errors.New("job not found")
		}
		if j.EncryptKey == "" || j.EncryptKey == "********" {
			j.EncryptKey = cur.EncryptKey
		}
		if j.MySQL != nil && cur.MySQL != nil {
			if j.MySQL.Password == "" || j.MySQL.Password == "********" {
				j.MySQL.Password = cur.MySQL.Password
			}
		}
		if j.Files != nil && j.Files.SFTP != nil && cur.Files != nil && cur.Files.SFTP != nil {
			if j.Files.SFTP.Password == "" || j.Files.SFTP.Password == "********" {
				j.Files.SFTP.Password = cur.Files.SFTP.Password
			}
			if j.Files.SFTP.PrivateKey == "" || j.Files.SFTP.PrivateKey == "********" {
				j.Files.SFTP.PrivateKey = cur.Files.SFTP.PrivateKey
			}
			if j.Files.SFTP.KeyPassphrase == "" || j.Files.SFTP.KeyPassphrase == "********" {
				j.Files.SFTP.KeyPassphrase = cur.Files.SFTP.KeyPassphrase
			}
		}
		if j.MikroTik != nil && cur.MikroTik != nil {
			if j.MikroTik.Password == "" || j.MikroTik.Password == "********" {
				j.MikroTik.Password = cur.MikroTik.Password
			}
			if j.MikroTik.PrivateKey == "" || j.MikroTik.PrivateKey == "********" {
				j.MikroTik.PrivateKey = cur.MikroTik.PrivateKey
			}
			if j.MikroTik.KeyPassphrase == "" || j.MikroTik.KeyPassphrase == "********" {
				j.MikroTik.KeyPassphrase = cur.MikroTik.KeyPassphrase
			}
		}
		j.CreatedAt = cur.CreatedAt
		j.UpdatedAt = now
	}

	stored := s.encryptJob(j)
	stored.HasIngestToken = false
	b, err := json.Marshal(stored)
	if err != nil {
		return models.BackupJob{}, err
	}
	enabledInt := 0
	if j.Enabled {
		enabledInt = 1
	}
	_, err = s.db.Exec(
		`INSERT INTO jobs (id, name, type, enabled, payload, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name, type=excluded.type, enabled=excluded.enabled, payload=excluded.payload, updated_at=excluded.updated_at`,
		j.ID, j.Name, string(j.Type), enabledInt, string(b),
		j.CreatedAt.Format(time.RFC3339Nano), j.UpdatedAt.Format(time.RFC3339Nano),
	)
	return j, err
}

func (s *Store) DeleteJob(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`DELETE FROM jobs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return errors.New("job not found")
	}
	if _, err := tx.Exec(`DELETE FROM ingest_tokens WHERE job_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM ingest_requests WHERE job_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Ingest tokens and idempotency records

func (s *Store) SetIngestToken(jobID, tokenHash string) error {
	_, err := s.db.Exec(
		`INSERT INTO ingest_tokens (job_id, token_hash, rotated_at) VALUES (?, ?, ?)
		 ON CONFLICT(job_id) DO UPDATE SET token_hash=excluded.token_hash, rotated_at=excluded.rotated_at`,
		jobID, tokenHash, time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) GetIngestToken(jobID string) (string, bool) {
	var hash string
	if err := s.db.QueryRow(`SELECT token_hash FROM ingest_tokens WHERE job_id = ?`, jobID).Scan(&hash); err != nil {
		return "", false
	}
	return hash, true
}

func (s *Store) HasIngestToken(jobID string) bool {
	_, ok := s.GetIngestToken(jobID)
	return ok
}

// ReserveIngestRequest records an idempotency key for a job/run. If the key already
// exists, it returns the previous run ID with reserved=false.
func (s *Store) GetIngestRequest(jobID, idemKeyHash string) (string, bool) {
	cutoff := time.Now().UTC().AddDate(0, 0, -30).Format(time.RFC3339Nano)
	var runID string
	if err := s.db.QueryRow(
		`SELECT run_id FROM ingest_requests WHERE job_id = ? AND idem_key_hash = ? AND created_at >= ?`,
		jobID, idemKeyHash, cutoff,
	).Scan(&runID); err != nil {
		return "", false
	}
	return runID, true
}

func (s *Store) ReserveIngestRequest(jobID, idemKeyHash, runID string) (existingRunID string, reserved bool, err error) {
	now := time.Now().UTC()
	cutoff := now.AddDate(0, 0, -30).Format(time.RFC3339Nano)
	tx, err := s.db.Begin()
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM ingest_requests WHERE job_id = ? AND created_at < ?`, jobID, cutoff); err != nil {
		return "", false, err
	}
	var prev string
	err = tx.QueryRow(
		`SELECT run_id FROM ingest_requests WHERE job_id = ? AND idem_key_hash = ?`,
		jobID, idemKeyHash,
	).Scan(&prev)
	if err == nil {
		return prev, false, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	if _, err := tx.Exec(
		`INSERT INTO ingest_requests (job_id, idem_key_hash, run_id, created_at) VALUES (?, ?, ?, ?)`,
		jobID, idemKeyHash, runID, now.Format(time.RFC3339Nano),
	); err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return "", true, nil
}

// Runs History

func (s *Store) ListRuns(limit int) []models.BackupRun {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT payload FROM runs ORDER BY julianday(started_at) DESC LIMIT ?`, limit)
	if err != nil {
		return []models.BackupRun{}
	}
	defer rows.Close()

	out := []models.BackupRun{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var r models.BackupRun
		if json.Unmarshal([]byte(raw), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

func (s *Store) SaveRun(r models.BackupRun) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		`INSERT INTO runs (id, job_id, started_at, status, payload)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET status=excluded.status, payload=excluded.payload`,
		r.ID, r.JobID, r.StartedAt.UTC().Format(time.RFC3339Nano), r.Status, string(b),
	)
	if err != nil {
		return err
	}

	// Keep only the latest maxRunsHistory rows
	_, _ = s.db.Exec(
		`DELETE FROM runs WHERE id NOT IN (
			SELECT id FROM runs ORDER BY julianday(started_at) DESC LIMIT ?
		)`,
		maxRunsHistory,
	)
	return nil
}

// SnapshotTo writes a consistent point-in-time SQLite backup copy using VACUUM INTO.
func (s *Store) SnapshotTo(destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return err
	}
	_ = os.Remove(destPath)
	_, err := s.db.Exec(`VACUUM INTO ?`, destPath)
	return err
}

// Admin Users (bcrypt hashed in SQLite)

func (s *Store) HasAdmin() bool {
	var cnt int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM users`).Scan(&cnt); err != nil {
		return false
	}
	return cnt > 0
}

func (s *Store) CreateInitialAdmin(username, passwordHash string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var cnt int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM users`).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return errors.New("akun admin sudah dibuat sebelumnya")
	}
	_, err = tx.Exec(
		`INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)`,
		username, passwordHash, time.Now().Format(time.RFC3339Nano),
	)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) GetUserByUsername(username string) (string, string, bool) {
	var u, h string
	err := s.db.QueryRow(`SELECT username, password_hash FROM users WHERE username = ?`, username).Scan(&u, &h)
	if err != nil {
		return "", "", false
	}
	return u, h, true
}
