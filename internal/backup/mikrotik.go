package backup

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/klauspost/pgzip"
	"golang.org/x/crypto/ssh"

	"gobackup-web/internal/models"
)

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
var routerPromptRe = regexp.MustCompile(`^\s*\[[^\]]+\]\s*>`)

func mikrotikSSHConfig(cfg *models.MikroTikConfig) (*ssh.ClientConfig, string, error) {
	sc := &models.SFTPConfig{
		Host:          strings.TrimSpace(cfg.Host),
		Port:          cfg.Port,
		User:          strings.TrimSpace(cfg.User),
		Password:      cfg.Password,
		PrivateKey:    cfg.PrivateKey,
		KeyPassphrase: cfg.KeyPassphrase,
		KnownHosts:    cfg.KnownHosts,
	}
	return buildSSHConfig(sc)
}

func buildMikrotikExportCommand(cfg *models.MikroTikConfig) string {
	cmd := "/export"
	if !cfg.FullConfig {
		cmd += " compact"
	}
	if cfg.ShowSensitive {
		cmd += " show-sensitive"
	}
	return cmd
}

func cleanMikrotikOutput(raw string) (string, error) {
	s := ansiEscapeRe.ReplaceAllString(raw, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	lines := strings.Split(s, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if routerPromptRe.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	out := strings.TrimSpace(strings.Join(kept, "\n"))
	if out == "" {
		return "", fmt.Errorf("output export MikroTik kosong")
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "bad command name") || strings.Contains(lower, "no such command") {
		return "", fmt.Errorf("router menolak perintah export: %s", out)
	}
	hasConfigLine := false
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "/") {
			hasConfigLine = true
			break
		}
	}
	if !hasConfigLine {
		return "", fmt.Errorf("output export MikroTik tidak berisi konfigurasi yang dikenali")
	}
	return out + "\n", nil
}

func dialMikroTikSSH(ctx context.Context, sshCfg *ssh.ClientConfig, addr string) (*ssh.Client, error) {
	d := &net.Dialer{Timeout: 20 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("gagal koneksi SSH ke %s: %w", addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, sshCfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("gagal handshake SSH ke %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

func runMikroTikCommand(ctx context.Context, client *ssh.Client, cmd string) (string, error) {
	sess, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("gagal membuka sesi SSH: %w", err)
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(cmd)
	}()

	select {
	case err := <-done:
		if err != nil {
			detail := strings.TrimSpace(ansiEscapeRe.ReplaceAllString(stderr.String(), ""))
			if detail == "" {
				detail = strings.TrimSpace(stdout.String())
			}
			if detail != "" {
				return "", fmt.Errorf("perintah %q gagal di router: %s (%w)", cmd, detail, err)
			}
			return "", fmt.Errorf("perintah %q gagal di router: %w", cmd, err)
		}
		return stdout.String(), nil
	case <-ctx.Done():
		_ = sess.Close()
		_ = client.Close()
		return "", ctx.Err()
	}
}

// ExportMikroTik connects to a RouterOS device over SSH and exports its configuration as a gzipped .rsc archive.
func ExportMikroTik(ctx context.Context, jobName string, cfg *models.MikroTikConfig, outDir string, ts string) (string, string, int64, error) {
	if cfg == nil {
		return "", "", 0, fmt.Errorf("konfigurasi MikroTik kosong")
	}
	if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.User) == "" {
		return "", "", 0, fmt.Errorf("host dan user MikroTik wajib diisi")
	}
	sshCfg, addr, err := mikrotikSSHConfig(cfg)
	if err != nil {
		return "", "", 0, err
	}
	client, err := dialMikroTikSSH(ctx, sshCfg, addr)
	if err != nil {
		return "", "", 0, err
	}
	defer client.Close()

	raw, err := runMikroTikCommand(ctx, client, buildMikrotikExportCommand(cfg))
	if err != nil {
		return "", "", 0, err
	}
	content, err := cleanMikrotikOutput(raw)
	if err != nil {
		return "", "", 0, err
	}

	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return "", "", 0, err
	}
	ts = resolveBackupTimestamp(ts)
	name := fmt.Sprintf("%s-mikrotik-%s.rsc.gz", SanitizeName(jobName), ts)
	localPath := filepath.Join(outDir, name)

	outFile, err := os.OpenFile(localPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", "", 0, err
	}
	fail := func(err error) (string, string, int64, error) {
		_ = outFile.Close()
		_ = os.Remove(localPath)
		return "", "", 0, err
	}

	gz := pgzip.NewWriter(outFile)
	if _, err := gz.Write([]byte(content)); err != nil {
		return fail(fmt.Errorf("gagal menulis arsip .rsc.gz: %w", err))
	}
	if err := gz.Close(); err != nil {
		return fail(fmt.Errorf("gagal menutup kompresi .rsc.gz: %w", err))
	}
	if err := outFile.Sync(); err != nil {
		return fail(err)
	}
	st, err := outFile.Stat()
	if err != nil {
		return fail(err)
	}
	if err := outFile.Close(); err != nil {
		return "", "", 0, err
	}
	return localPath, name, st.Size(), nil
}

// TestMikroTik verifies SSH credentials and that the target responds as a RouterOS device.
func TestMikroTik(ctx context.Context, cfg *models.MikroTikConfig) error {
	if cfg == nil {
		return fmt.Errorf("konfigurasi MikroTik kosong")
	}
	if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.User) == "" {
		return fmt.Errorf("host dan user MikroTik wajib diisi")
	}
	sshCfg, addr, err := mikrotikSSHConfig(cfg)
	if err != nil {
		return err
	}
	client, err := dialMikroTikSSH(ctx, sshCfg, addr)
	if err != nil {
		return err
	}
	defer client.Close()

	out, err := runMikroTikCommand(ctx, client, "/system identity print")
	if err != nil {
		return err
	}
	if strings.TrimSpace(out) == "" {
		return fmt.Errorf("router tidak mengembalikan output /system identity print")
	}
	return nil
}
