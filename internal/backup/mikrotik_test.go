package backup

import (
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"gobackup-web/internal/models"
)

func TestBuildMikrotikExportCommand(t *testing.T) {
	cases := []struct {
		name string
		cfg  models.MikroTikConfig
		want string
	}{
		{"default compact", models.MikroTikConfig{}, "/export compact"},
		{"full config", models.MikroTikConfig{FullConfig: true}, "/export"},
		{"show sensitive compact", models.MikroTikConfig{ShowSensitive: true}, "/export compact show-sensitive"},
		{"show sensitive full", models.MikroTikConfig{FullConfig: true, ShowSensitive: true}, "/export show-sensitive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildMikrotikExportCommand(&tc.cfg); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCleanMikrotikOutput(t *testing.T) {
	raw := "\x1b[32m[admin@MikroTik] > /export compact\x1b[0m\r\n" +
		"# jan/01/2025\r\n" +
		"/interface bridge\r\n" +
		"add name=bridge1\r\n" +
		"\r\n" +
		"[admin@MikroTik] > \r\n"
	got, err := cleanMikrotikOutput(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "# jan/01/2025\n/interface bridge\nadd name=bridge1\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	if _, err := cleanMikrotikOutput("   \n\n"); err == nil {
		t.Fatal("expected error for empty output")
	}
	if _, err := cleanMikrotikOutput("bad command name export (line 1 column 1)"); err == nil {
		t.Fatal("expected error for router command error")
	}
	if _, err := cleanMikrotikOutput("some random text without config"); err == nil {
		t.Fatal("expected error when output has no config lines")
	}
}

func startFakeRouter(t *testing.T, output string) (string, int) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "admin" && string(pass) == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("auth failed")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					_ = c.Close()
					return
				}
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "unknown")
						continue
					}
					ch, requests, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range requests {
							if req.Type != "exec" {
								_ = req.Reply(false, nil)
								continue
							}
							_ = req.Reply(true, nil)
							_, _ = ch.Write([]byte(output))
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
							return
						}
					}()
				}
			}(conn)
		}
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return host, port
}

func TestExportMikroTik(t *testing.T) {
	routerOutput := "[admin@MikroTik] > /export compact\r\n# header\r\n/interface bridge\r\nadd name=bridge1\r\n"
	host, port := startFakeRouter(t, routerOutput)

	cfg := &models.MikroTikConfig{Host: host, Port: port, User: "admin", Password: "secret"}
	outDir := t.TempDir()
	localPath, remoteName, size, err := ExportMikroTik(context.Background(), "Router Core", cfg, outDir, "")
	if err != nil {
		t.Fatalf("ExportMikroTik error: %v", err)
	}
	if !strings.HasPrefix(remoteName, "router-core-mikrotik-") || !strings.HasSuffix(remoteName, ".rsc.gz") {
		t.Fatalf("unexpected remote name: %s", remoteName)
	}
	st, err := os.Stat(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != size || size == 0 {
		t.Fatalf("size mismatch: stat=%d returned=%d", st.Size(), size)
	}

	if _, err := VerifyGzipAndHash(localPath); err != nil {
		t.Fatalf("gzip verify failed: %v", err)
	}

	f, err := os.Open(localPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	want := "# header\n/interface bridge\nadd name=bridge1\n"
	if string(content) != want {
		t.Fatalf("content mismatch:\ngot  %q\nwant %q", string(content), want)
	}
}

func TestTestMikroTik(t *testing.T) {
	host, port := startFakeRouter(t, "name: RouterLab\r\n")
	ctx := context.Background()

	okCfg := &models.MikroTikConfig{Host: host, Port: port, User: "admin", Password: "secret"}
	if err := TestMikroTik(ctx, okCfg); err != nil {
		t.Fatalf("expected success, got %v", err)
	}

	badCfg := &models.MikroTikConfig{Host: host, Port: port, User: "admin", Password: "wrong"}
	if err := TestMikroTik(ctx, badCfg); err == nil {
		t.Fatal("expected auth error")
	}
}
