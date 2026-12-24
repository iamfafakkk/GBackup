package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"

	"gobackup-web/internal/models"
)

// GDriveProvider uploads backups to a Google Drive folder.
type GDriveProvider struct {
	dest    models.Destination
	service *drive.Service
}

// NewGDriveProvider uploads backups to a Google Drive folder using either OAuth
// (user's own quota, refresh token) or a Service Account JSON.
func NewGDriveProvider(d models.Destination) (*GDriveProvider, error) {
	if strings.TrimSpace(d.FolderID) == "" {
		return nil, fmt.Errorf("folder ID Google Drive wajib diisi")
	}

	ctx := context.Background()
	var opts []option.ClientOption
	if strings.TrimSpace(d.OAuthRefreshToken) != "" {
		if strings.TrimSpace(d.OAuthClientID) == "" || strings.TrimSpace(d.OAuthClientSecret) == "" {
			return nil, fmt.Errorf("OAuth Client ID dan Client Secret wajib diisi")
		}
		cfg := &oauth2.Config{
			ClientID:     strings.TrimSpace(d.OAuthClientID),
			ClientSecret: strings.TrimSpace(d.OAuthClientSecret),
			Endpoint:     google.Endpoint,
			Scopes:       []string{drive.DriveScope},
		}
		ts := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: strings.TrimSpace(d.OAuthRefreshToken)})
		opts = append(opts, option.WithTokenSource(ts))
	} else {
		if strings.TrimSpace(d.ServiceAccountJSON) == "" {
			return nil, fmt.Errorf("Service Account JSON wajib diisi (atau hubungkan Google Drive via OAuth)")
		}
		opts = append(opts,
			option.WithCredentialsJSON([]byte(d.ServiceAccountJSON)),
			option.WithScopes(drive.DriveScope),
		)
	}

	srv, err := drive.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("gagal inisialisasi Google Drive API: %w", err)
	}
	return &GDriveProvider{dest: d, service: srv}, nil
}

func (p *GDriveProvider) Test(ctx context.Context) error {
	_, err := p.service.Files.Get(p.dest.FolderID).
		Context(ctx).
		Fields("id, name, mimeType").
		SupportsAllDrives(true).
		Do()
	if err != nil {
		return fmt.Errorf("gagal akses folder Google Drive (%s): %w", p.dest.FolderID, err)
	}
	return nil
}

func (p *GDriveProvider) Upload(ctx context.Context, localPath, remoteName, contentType string) (string, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	meta := &drive.File{
		Name:     remoteName,
		Parents:  []string{p.dest.FolderID},
		MimeType: contentType,
	}
	created, err := p.service.Files.Create(meta).
		Context(ctx).
		Media(f).
		Fields("id, name").
		SupportsAllDrives(true).
		Do()
	if err != nil {
		return "", fmt.Errorf("upload ke Google Drive gagal: %w", err)
	}
	return fmt.Sprintf("gdrive://%s/%s (%s)", p.dest.FolderID, created.Name, created.Id), nil
}

func (p *GDriveProvider) List(ctx context.Context, jobPrefix string) ([]models.RemoteFile, error) {
	query := fmt.Sprintf("'%s' in parents and trashed = false", p.dest.FolderID)
	if strings.TrimSpace(jobPrefix) != "" {
		esc := strings.ReplaceAll(jobPrefix, "'", "\\'")
		query += fmt.Sprintf(" and name contains '%s'", esc)
	}
	var files []models.RemoteFile
	pageToken := ""
	for {
		call := p.service.Files.List().
			Context(ctx).
			Q(query).
			PageSize(100).
			Fields("nextPageToken, files(id, name, size, createdTime)").
			OrderBy("createdTime desc").
			SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true)
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}
		list, err := call.Do()
		if err != nil {
			return nil, err
		}
		for _, f := range list.Files {
			t, _ := time.Parse(time.RFC3339, f.CreatedTime)
			files = append(files, models.RemoteFile{
				Key:          f.Id,
				Name:         f.Name,
				SizeBytes:    f.Size,
				LastModified: t,
			})
		}
		if list.NextPageToken == "" {
			break
		}
		pageToken = list.NextPageToken
	}
	return files, nil
}

func (p *GDriveProvider) Open(ctx context.Context, fileID string) (io.ReadCloser, string, int64, error) {
	meta, err := p.service.Files.Get(fileID).
		Context(ctx).
		Fields("id, name, size").
		SupportsAllDrives(true).
		Do()
	if err != nil {
		return nil, "", 0, err
	}
	resp, err := p.service.Files.Get(fileID).
		Context(ctx).
		SupportsAllDrives(true).
		Download()
	if err != nil {
		return nil, "", 0, err
	}
	return resp.Body, meta.Name, meta.Size, nil
}

func (p *GDriveProvider) Delete(ctx context.Context, fileID string) error {
	return p.service.Files.Delete(fileID).Context(ctx).SupportsAllDrives(true).Do()
}

func (p *GDriveProvider) Prune(ctx context.Context, jobPrefix string, retainCount int) (int, error) {
	if retainCount <= 0 {
		return 0, nil
	}
	files, err := p.List(ctx, jobPrefix)
	if err != nil {
		return 0, err
	}
	if len(files) <= retainCount {
		return 0, nil
	}

	deleted := 0
	for _, f := range files[retainCount:] {
		if delErr := p.Delete(ctx, f.Key); delErr == nil {
			deleted++
		}
	}
	return deleted, nil
}
