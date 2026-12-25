package models

import "time"

// DestinationType identifies the cloud storage backend.
type DestinationType string

const (
	DestR2     DestinationType = "r2"
	DestS3     DestinationType = "s3"
	DestGDrive DestinationType = "gdrive"
)

// JobType identifies the backup source type.
type JobType string

const (
	JobMySQL    JobType = "mysql"
	JobFiles    JobType = "files"
	JobMikroTik JobType = "mikrotik"
	JobIngest   JobType = "ingest"
)

// NotificationSettings stores global alert settings (Telegram / Webhook / WhatsApp gateway).
type NotificationSettings struct {
	Enabled         bool   `json:"enabled"`
	NotifyOnSuccess bool   `json:"notify_on_success"` // false = only failed/partial
	TelegramToken   string `json:"telegram_token,omitempty"`
	TelegramChatID  string `json:"telegram_chat_id,omitempty"`
	WebhookURL      string `json:"webhook_url,omitempty"`
	WebhookSecret   string `json:"webhook_secret,omitempty"`
}

// AppSettings stores global runtime settings persisted in store.
type AppSettings struct {
	MinFreeDiskMB         int                  `json:"min_free_disk_mb"` // 0 = disable disk check
	BackupTimestampFormat string               `json:"backup_timestamp_format,omitempty"`
	BackupTimezone        string               `json:"backup_timezone,omitempty"`
	Notifications         NotificationSettings `json:"notifications"`
}

// Sanitized returns a copy of AppSettings with tokens/secrets masked.
func (s AppSettings) Sanitized() AppSettings {
	c := s
	if c.Notifications.TelegramToken != "" {
		c.Notifications.TelegramToken = "********"
	}
	if c.Notifications.WebhookSecret != "" {
		c.Notifications.WebhookSecret = "********"
	}
	return c
}

// RemoteFile represents a stored backup archive in R2, S3, or Google Drive.
type RemoteFile struct {
	Key          string    `json:"key"`
	Name         string    `json:"name"`
	SizeBytes    int64     `json:"size_bytes"`
	LastModified time.Time `json:"last_modified"`
	JobID        string    `json:"job_id,omitempty"`
	JobName      string    `json:"job_name,omitempty"`
	JobType      JobType   `json:"job_type,omitempty"`
}

// Destination stores credentials and configuration for R2, S3, or Google Drive.
type Destination struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Type      DestinationType `json:"type"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`

	// S3 / Cloudflare R2 fields
	Endpoint     string `json:"endpoint,omitempty"`
	Region       string `json:"region,omitempty"`
	Bucket       string `json:"bucket,omitempty"`
	Prefix       string `json:"prefix,omitempty"`
	AccessKey    string `json:"access_key,omitempty"`
	SecretKey    string `json:"secret_key,omitempty"`
	UsePathStyle bool   `json:"use_path_style,omitempty"`

	// Google Drive fields
	FolderID           string `json:"folder_id,omitempty"`
	ServiceAccountJSON string `json:"service_account_json,omitempty"`
	OAuthClientID      string `json:"oauth_client_id,omitempty"`
	OAuthClientSecret  string `json:"oauth_client_secret,omitempty"`
	OAuthRefreshToken  string `json:"oauth_refresh_token,omitempty"`
	OAuthConnected     bool   `json:"oauth_connected,omitempty"`
}

// Sanitized returns a copy safe for JSON API responses (secrets masked).
func (d Destination) Sanitized() Destination {
	c := d
	if c.SecretKey != "" {
		c.SecretKey = "********"
	}
	if c.ServiceAccountJSON != "" {
		c.ServiceAccountJSON = "********"
	}
	if c.OAuthClientSecret != "" {
		c.OAuthClientSecret = "********"
	}
	c.OAuthConnected = c.OAuthRefreshToken != ""
	if c.OAuthRefreshToken != "" {
		c.OAuthRefreshToken = "********"
	}
	return c
}

// MySQLConfig holds mysqldump connection and dump options.
type MySQLConfig struct {
	Host              string   `json:"host"`
	Port              int      `json:"port"`
	User              string   `json:"user"`
	Password          string   `json:"password"`
	Database          string   `json:"database"` // Empty or "*" means --all-databases
	SingleTransaction bool     `json:"single_transaction"`
	Routines          bool     `json:"routines"`
	Triggers          bool     `json:"triggers"`
	Events            bool     `json:"events"`
	ExtraArgs         string   `json:"extra_args,omitempty"`
	ExcludeDataTables []string `json:"exclude_data_tables,omitempty"` // tables included as schema only (no rows)
}

// SFTPConfig holds SSH/SFTP connection credentials for remote file backups.
type SFTPConfig struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	Password      string `json:"password,omitempty"`
	PrivateKey    string `json:"private_key,omitempty"`
	KeyPassphrase string `json:"key_passphrase,omitempty"`
	KnownHosts    string `json:"known_hosts,omitempty"`
	RemotePath    string `json:"remote_path"`
}

// FilesConfig holds directory/file backup options (local or remote SFTP/SSH).
type FilesConfig struct {
	SourceMode string      `json:"source_mode,omitempty"` // "local" (default) or "sftp"
	SourcePath string      `json:"source_path"`
	SFTP       *SFTPConfig `json:"sftp,omitempty"`
	Excludes   []string    `json:"excludes,omitempty"`
}

// MikroTikConfig holds SSH connection and export options for RouterOS config backups.
type MikroTikConfig struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	Password      string `json:"password,omitempty"`
	PrivateKey    string `json:"private_key,omitempty"`
	KeyPassphrase string `json:"key_passphrase,omitempty"`
	KnownHosts    string `json:"known_hosts,omitempty"`
	FullConfig    bool   `json:"full_config,omitempty"`
	ShowSensitive bool   `json:"show_sensitive,omitempty"`
}

// BackupJob represents a scheduled or manual backup task.
type BackupJob struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Type           JobType         `json:"type"`
	Enabled        bool            `json:"enabled"`
	Schedule       string          `json:"schedule"` // Cron expression or @hourly/@daily/@weekly
	DestinationIDs []string        `json:"destination_ids"`
	RetentionCount int             `json:"retention_count"` // 0 = keep all
	Encrypt        bool            `json:"encrypt"`
	EncryptKey     string          `json:"encrypt_key,omitempty"`
	MySQL          *MySQLConfig    `json:"mysql,omitempty"`
	Files          *FilesConfig    `json:"files,omitempty"`
	MikroTik       *MikroTikConfig `json:"mikrotik,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`

	// Runtime computed fields (not persisted)
	NextRun        *time.Time `json:"next_run,omitempty"`
	IsRunning      bool       `json:"is_running,omitempty"`
	HasIngestToken bool       `json:"has_ingest_token,omitempty"`
}

// Sanitized returns a copy with MySQL password, SFTP secrets, and encryption key masked.
func (j BackupJob) Sanitized() BackupJob {
	c := j
	if c.EncryptKey != "" {
		c.EncryptKey = "********"
	}
	if j.MySQL != nil {
		m := *j.MySQL
		if m.Password != "" {
			m.Password = "********"
		}
		c.MySQL = &m
	}
	if j.Files != nil {
		f := *j.Files
		if j.Files.SFTP != nil {
			sf := *j.Files.SFTP
			if sf.Password != "" {
				sf.Password = "********"
			}
			if sf.PrivateKey != "" {
				sf.PrivateKey = "********"
			}
			if sf.KeyPassphrase != "" {
				sf.KeyPassphrase = "********"
			}
			f.SFTP = &sf
		}
		c.Files = &f
	}
	if j.MikroTik != nil {
		mt := *j.MikroTik
		if mt.Password != "" {
			mt.Password = "********"
		}
		if mt.PrivateKey != "" {
			mt.PrivateKey = "********"
		}
		if mt.KeyPassphrase != "" {
			mt.KeyPassphrase = "********"
		}
		c.MikroTik = &mt
	}
	return c
}

// BackupRun records one execution of a backup job.
type BackupRun struct {
	ID             string     `json:"id"`
	JobID          string     `json:"job_id"`
	JobName        string     `json:"job_name"`
	JobType        JobType    `json:"job_type"`
	Trigger        string     `json:"trigger"` // "schedule" or "manual"
	Status         string     `json:"status"`  // "running", "success", "partial", "failed"
	Filename       string     `json:"filename,omitempty"`
	SizeBytes      int64      `json:"size_bytes"`
	Encrypted      bool       `json:"encrypted,omitempty"`
	ChecksumSHA256 string     `json:"checksum_sha256,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	DurationMs     int64      `json:"duration_ms"`
	Destinations   []string   `json:"destinations,omitempty"`
	UploadDetails  []string   `json:"upload_details,omitempty"`
	Log            string     `json:"log"`
}

// AppData is the persisted JSON structure.
type AppData struct {
	Settings     AppSettings   `json:"settings"`
	Destinations []Destination `json:"destinations"`
	Jobs         []BackupJob   `json:"jobs"`
	Runs         []BackupRun   `json:"runs"`
}
