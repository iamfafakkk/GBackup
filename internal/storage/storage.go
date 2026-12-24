package storage

import (
	"context"
	"fmt"
	"io"

	"gobackup-web/internal/models"
)

// Provider is the common interface for R2, S3, and Google Drive backends.
type Provider interface {
	Test(ctx context.Context) error
	Upload(ctx context.Context, localPath, remoteName, contentType string) (string, error)
	Prune(ctx context.Context, jobPrefix string, retainCount int) (int, error)
	List(ctx context.Context, prefix string) ([]models.RemoteFile, error)
	Open(ctx context.Context, remoteKey string) (io.ReadCloser, string, int64, error)
	Delete(ctx context.Context, remoteKey string) error
}

// NewProvider instantiates the storage provider from a Destination config.
func NewProvider(d models.Destination) (Provider, error) {
	switch d.Type {
	case models.DestR2, models.DestS3:
		return NewS3Provider(d)
	case models.DestGDrive:
		return NewGDriveProvider(d)
	default:
		return nil, fmt.Errorf("tipe destinasi tidak dikenal: %s", d.Type)
	}
}
