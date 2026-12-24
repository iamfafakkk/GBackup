package models

import (
	"testing"
	"time"
)

func TestBackupJobSanitizedMikroTik(t *testing.T) {
	j := BackupJob{
		ID:   "j1",
		Name: "router",
		Type: JobMikroTik,
		MikroTik: &MikroTikConfig{
			Host:          "192.168.88.1",
			Port:          22,
			User:          "admin",
			Password:      "secret-pass",
			PrivateKey:    "-----BEGIN-----\nkey",
			KeyPassphrase: "key-pass",
			KnownHosts:    "192.168.88.1 ssh-ed25519 AAAA",
			FullConfig:    true,
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	s := j.Sanitized()
	if s.MikroTik == nil {
		t.Fatal("expected MikroTik config")
	}
	if s.MikroTik.Password != "********" || s.MikroTik.PrivateKey != "********" || s.MikroTik.KeyPassphrase != "********" {
		t.Fatalf("secrets not masked: %+v", *s.MikroTik)
	}
	if s.MikroTik.Host != "192.168.88.1" || s.MikroTik.User != "admin" || !s.MikroTik.FullConfig {
		t.Fatalf("non-secret fields altered: %+v", *s.MikroTik)
	}
	if j.MikroTik.Password == "********" {
		t.Fatal("Sanitized mutated original job")
	}
}
