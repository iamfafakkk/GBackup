package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"gobackup-web/internal/models"
)

// S3Provider supports AWS S3, Cloudflare R2, MinIO, Wasabi, and other S3-compatible stores.
type S3Provider struct {
	dest   models.Destination
	client *s3.Client
}

func NewS3Provider(d models.Destination) (*S3Provider, error) {
	if strings.TrimSpace(d.Bucket) == "" {
		return nil, fmt.Errorf("bucket wajib diisi")
	}
	if strings.TrimSpace(d.AccessKey) == "" || strings.TrimSpace(d.SecretKey) == "" {
		return nil, fmt.Errorf("access key dan secret key wajib diisi")
	}

	region := strings.TrimSpace(d.Region)
	if region == "" {
		if d.Type == models.DestR2 {
			region = "auto"
		} else {
			region = "us-east-1"
		}
	}

	cfg, err := config.LoadDefaultConfig(
		context.Background(),
		config.WithRegion(region),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(d.AccessKey, d.SecretKey, "")),
	)
	if err != nil {
		return nil, fmt.Errorf("gagal load konfigurasi S3/R2: %w", err)
	}

	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if ep := strings.TrimSpace(d.Endpoint); ep != "" {
			o.BaseEndpoint = aws.String(ep)
		}
		o.UsePathStyle = d.UsePathStyle
	})

	return &S3Provider{dest: d, client: client}, nil
}

func (p *S3Provider) objectKey(remoteName string) string {
	prefix := strings.Trim(strings.TrimSpace(p.dest.Prefix), "/")
	if prefix == "" {
		return remoteName
	}
	if remoteName == "" {
		return prefix + "/"
	}
	return path.Join(prefix, remoteName)
}

func (p *S3Provider) Test(ctx context.Context) error {
	_, err := p.client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: aws.String(p.dest.Bucket),
	})
	if err != nil {
		return fmt.Errorf("gagal akses bucket %s: %w", p.dest.Bucket, err)
	}
	return nil
}

func (p *S3Provider) Upload(ctx context.Context, localPath, remoteName, contentType string) (string, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	key := p.objectKey(remoteName)
	uploader := manager.NewUploader(p.client)
	_, err = uploader.Upload(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(p.dest.Bucket),
		Key:         aws.String(key),
		Body:        f,
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return "", fmt.Errorf("upload ke %s gagal: %w", p.dest.Name, err)
	}
	return fmt.Sprintf("s3://%s/%s", p.dest.Bucket, key), nil
}

func (p *S3Provider) List(ctx context.Context, jobPrefix string) ([]models.RemoteFile, error) {
	prefix := p.objectKey(jobPrefix)
	var files []models.RemoteFile
	var contToken *string

	for {
		out, err := p.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket:            aws.String(p.dest.Bucket),
			Prefix:            aws.String(prefix),
			ContinuationToken: contToken,
		})
		if err != nil {
			return nil, err
		}
		for _, obj := range out.Contents {
			key := aws.ToString(obj.Key)
			files = append(files, models.RemoteFile{
				Key:          key,
				Name:         path.Base(key),
				SizeBytes:    aws.ToInt64(obj.Size),
				LastModified: aws.ToTime(obj.LastModified),
			})
		}
		if !aws.ToBool(out.IsTruncated) || out.NextContinuationToken == nil {
			break
		}
		contToken = out.NextContinuationToken
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].LastModified.After(files[j].LastModified)
	})
	return files, nil
}

func (p *S3Provider) Open(ctx context.Context, remoteKey string) (io.ReadCloser, string, int64, error) {
	out, err := p.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(p.dest.Bucket),
		Key:    aws.String(remoteKey),
	})
	if err != nil {
		return nil, "", 0, err
	}
	return out.Body, path.Base(remoteKey), aws.ToInt64(out.ContentLength), nil
}

func (p *S3Provider) Delete(ctx context.Context, remoteKey string) error {
	_, err := p.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(p.dest.Bucket),
		Key:    aws.String(remoteKey),
	})
	return err
}

func (p *S3Provider) Prune(ctx context.Context, jobPrefix string, retainCount int) (int, error) {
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
