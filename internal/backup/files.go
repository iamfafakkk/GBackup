package backup

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/pgzip"

	"gobackup-web/internal/models"
)

// ArchiveFiles creates a .tar.gz archive using parallel pgzip from a directory or single file.
func ArchiveFiles(ctx context.Context, jobName string, cfg *models.FilesConfig, outDir string) (string, string, int64, error) {
	if cfg == nil || strings.TrimSpace(cfg.SourcePath) == "" {
		return "", "", 0, fmt.Errorf("source path backup file kosong")
	}
	src := filepath.Clean(strings.TrimSpace(cfg.SourcePath))
	info, err := os.Stat(src)
	if err != nil {
		return "", "", 0, fmt.Errorf("path tidak dapat diakses: %w", err)
	}

	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", "", 0, err
	}

	ts := time.Now().Format("20060102-150405")
	filename := fmt.Sprintf("%s-files-%s.tar.gz", SanitizeName(jobName), ts)
	fullPath := filepath.Join(outDir, filename)

	outFile, err := os.Create(fullPath)
	if err != nil {
		return "", "", 0, err
	}
	defer outFile.Close()

	gzWriter := pgzip.NewWriter(outFile)
	tarWriter := tar.NewWriter(gzWriter)

	cleanup := func(e error) (string, string, int64, error) {
		_ = tarWriter.Close()
		_ = gzWriter.Close()
		_ = os.Remove(fullPath)
		return "", "", 0, e
	}

	if !info.IsDir() {
		if err := addFileToTar(tarWriter, src, info.Name(), info); err != nil {
			return cleanup(err)
		}
	} else {
		baseName := filepath.Base(src)
		err = filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			rel, err := filepath.Rel(src, path)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}
			if shouldExclude(rel, d.Name(), cfg.Excludes) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			fi, err := d.Info()
			if err != nil {
				return err
			}
			tarName := filepath.ToSlash(filepath.Join(baseName, rel))
			return addFileToTar(tarWriter, path, tarName, fi)
		})
		if err != nil {
			return cleanup(err)
		}
	}

	if err := tarWriter.Close(); err != nil {
		_ = gzWriter.Close()
		_ = os.Remove(fullPath)
		return "", "", 0, err
	}
	if err := gzWriter.Close(); err != nil {
		_ = os.Remove(fullPath)
		return "", "", 0, err
	}

	fi, err := outFile.Stat()
	if err != nil {
		return "", "", 0, err
	}
	return fullPath, filename, fi.Size(), nil
}

func addFileToTar(tw *tar.Writer, fullPath, tarName string, fi os.FileInfo) error {
	header, err := tar.FileInfoHeader(fi, "")
	if err != nil {
		return err
	}
	header.Name = tarName

	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(fullPath)
		if err != nil {
			return err
		}
		header.Linkname = target
		return tw.WriteHeader(header)
	}

	if err := tw.WriteHeader(header); err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return nil
	}

	f, err := os.Open(fullPath)
	if err != nil {
		return err
	}
	defer f.Close()

	_, err = io.Copy(tw, f)
	return err
}

func shouldExclude(relPath, baseName string, patterns []string) bool {
	relSlash := filepath.ToSlash(relPath)
	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if matched, _ := filepath.Match(p, baseName); matched {
			return true
		}
		if matched, _ := filepath.Match(p, relSlash); matched {
			return true
		}
		if strings.HasPrefix(relSlash, strings.TrimSuffix(p, "/")+"/") || relSlash == strings.TrimSuffix(p, "/") {
			return true
		}
	}
	return false
}
