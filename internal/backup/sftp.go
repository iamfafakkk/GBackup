package backup

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/pgzip"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"gobackup-web/internal/models"
)

func buildSSHConfig(sc *models.SFTPConfig) (*ssh.ClientConfig, string, error) {
	if sc == nil {
		return nil, "", fmt.Errorf("konfigurasi SFTP kosong")
	}
	host := strings.TrimSpace(sc.Host)
	user := strings.TrimSpace(sc.User)
	port := sc.Port
	if port <= 0 {
		port = 22
	}
	if host == "" || user == "" {
		return nil, "", fmt.Errorf("host dan user SFTP wajib diisi")
	}

	var authMethods []ssh.AuthMethod
	if keyPEM := strings.TrimSpace(sc.PrivateKey); keyPEM != "" {
		var (
			signer ssh.Signer
			err    error
		)
		if sc.KeyPassphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(keyPEM), []byte(sc.KeyPassphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(keyPEM))
		}
		if err != nil {
			return nil, "", fmt.Errorf("gagal parse SSH private key: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	}
	if sc.Password != "" {
		authMethods = append(authMethods, ssh.Password(sc.Password))
	}
	if len(authMethods) == 0 {
		return nil, "", fmt.Errorf("isi password atau SSH private key untuk SFTP")
	}

	hostKeyCB := ssh.InsecureIgnoreHostKey()
	if kh := strings.TrimSpace(sc.KnownHosts); kh != "" {
		tmpKH, err := os.CreateTemp("", "gobackup_kh_*")
		if err != nil {
			return nil, "", err
		}
		tmpName := tmpKH.Name()
		_, writeErr := tmpKH.WriteString(kh + "\n")
		_ = tmpKH.Close()
		defer os.Remove(tmpName)
		if writeErr != nil {
			return nil, "", writeErr
		}
		cb, err := knownhosts.New(tmpName)
		if err != nil {
			return nil, "", fmt.Errorf("format known_hosts tidak valid: %w", err)
		}
		hostKeyCB = cb
	}

	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            authMethods,
		HostKeyCallback: hostKeyCB,
		Timeout:         20 * time.Second,
	}
	return cfg, net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// TestSFTP verifies SSH login, optional known_hosts verification, and remote path access.
func TestSFTP(ctx context.Context, sc *models.SFTPConfig) error {
	if sc == nil || strings.TrimSpace(sc.RemotePath) == "" {
		return fmt.Errorf("remote path SFTP wajib diisi")
	}
	sshCfg, addr, err := buildSSHConfig(sc)
	if err != nil {
		return err
	}
	sshClient, err := ssh.Dial("tcp", addr, sshCfg)
	if err != nil {
		return fmt.Errorf("gagal koneksi SSH ke %s: %w", addr, err)
	}
	defer sshClient.Close()

	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		return fmt.Errorf("gagal membuka sesi SFTP: %w", err)
	}
	defer sftpClient.Close()

	cleanRemote := path.Clean(strings.TrimSpace(sc.RemotePath))
	if _, err := sftpClient.Stat(cleanRemote); err != nil {
		return fmt.Errorf("remote path tidak dapat diakses (%s): %w", cleanRemote, err)
	}
	_ = ctx
	return nil
}

// ArchiveSFTP connects to a remote SSH/SFTP server, walks remotePath, and streams
// matching files directly into a compressed .tar.gz archive using parallel pgzip.
func ArchiveSFTP(ctx context.Context, jobName string, cfg *models.FilesConfig, outDir string, ts string) (string, string, int64, error) {
	if cfg == nil || cfg.SFTP == nil {
		return "", "", 0, fmt.Errorf("konfigurasi SFTP kosong")
	}
	sc := cfg.SFTP
	remotePath := strings.TrimSpace(sc.RemotePath)
	if remotePath == "" {
		return "", "", 0, fmt.Errorf("remote path SFTP wajib diisi")
	}

	sshCfg, addr, err := buildSSHConfig(sc)
	if err != nil {
		return "", "", 0, err
	}
	sshClient, err := ssh.Dial("tcp", addr, sshCfg)
	if err != nil {
		return "", "", 0, fmt.Errorf("gagal koneksi SSH ke %s: %w", addr, err)
	}
	defer sshClient.Close()

	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		return "", "", 0, fmt.Errorf("gagal membuka sesi SFTP: %w", err)
	}
	defer sftpClient.Close()

	cleanRemote := path.Clean(remotePath)
	rootInfo, err := sftpClient.Stat(cleanRemote)
	if err != nil {
		return "", "", 0, fmt.Errorf("remote path tidak dapat diakses (%s): %w", cleanRemote, err)
	}

	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", "", 0, err
	}

	ts = resolveBackupTimestamp(ts)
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

	addRemoteFile := func(rPath, tarName string, fi os.FileInfo) error {
		header, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			return err
		}
		header.Name = tarName
		if fi.Mode()&os.ModeSymlink != 0 {
			target, err := sftpClient.ReadLink(rPath)
			if err != nil {
				return err
			}
			header.Linkname = target
			return tarWriter.WriteHeader(header)
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		rf, err := sftpClient.Open(rPath)
		if err != nil {
			return err
		}
		defer rf.Close()
		_, err = io.Copy(tarWriter, rf)
		return err
	}

	if !rootInfo.IsDir() {
		if err := addRemoteFile(cleanRemote, rootInfo.Name(), rootInfo); err != nil {
			return cleanup(err)
		}
	} else {
		baseName := path.Base(cleanRemote)
		if baseName == "/" || baseName == "." {
			baseName = "remote"
		}
		walker := sftpClient.Walk(cleanRemote)
		for walker.Step() {
			select {
			case <-ctx.Done():
				return cleanup(ctx.Err())
			default:
			}
			if err := walker.Err(); err != nil {
				return cleanup(err)
			}
			cur := walker.Path()
			if cur == cleanRemote {
				continue
			}
			rel := strings.TrimPrefix(cur, cleanRemote)
			rel = strings.TrimPrefix(rel, "/")
			if rel == "" {
				continue
			}
			fi := walker.Stat()
			if shouldExclude(rel, fi.Name(), cfg.Excludes) {
				if fi.IsDir() {
					walker.SkipDir()
				}
				continue
			}
			tarName := path.Join(baseName, rel)
			if err := addRemoteFile(cur, tarName, fi); err != nil {
				return cleanup(err)
			}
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
