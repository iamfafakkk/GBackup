package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// FreeDiskMB returns available free space in MB for the given directory.
func FreeDiskMB(dir string) (uint64, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	freeBytes := stat.Bavail * uint64(stat.Bsize)
	return freeBytes / (1024 * 1024), nil
}

// CheckDiskSpace verifies dir has at least minFreeMB available.
func CheckDiskSpace(dir string, minFreeMB int) (uint64, error) {
	freeMB, err := FreeDiskMB(dir)
	if err != nil {
		return 0, err
	}
	if minFreeMB > 0 && freeMB < uint64(minFreeMB) {
		return freeMB, fmt.Errorf("sisa disk di %s hanya %d MB (minimum %d MB)", dir, freeMB, minFreeMB)
	}
	return freeMB, nil
}

// CleanupStaleTemp removes orphaned archive/temp files left in tmpDir after a crash or reboot.
func CleanupStaleTemp(tmpDir string) (int, error) {
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if strings.HasSuffix(name, ".gz") || strings.HasSuffix(name, ".gz.enc") || strings.HasSuffix(name, ".tmp") {
			if rmErr := os.Remove(filepath.Join(tmpDir, e.Name())); rmErr == nil {
				removed++
			}
		}
	}
	return removed, nil
}
