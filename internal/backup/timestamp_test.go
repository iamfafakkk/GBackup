package backup

import (
	"strings"
	"testing"
	"time"
)

func TestFormatTimestamp(t *testing.T) {
	utc := time.Date(2026, 12, 24, 16, 24, 5, 0, time.UTC)
	wib, err := LoadBackupLocation("Asia/Jakarta")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		format string
		loc    *time.Location
		want   string
	}{
		{"", wib, "20261224-232405"},
		{"YYYYMMDD-HHmmss", wib, "20261224-232405"},
		{"YYYY-MM-DD_HH-mm-ss", wib, "2026-12-24_23-24-05"},
		{"YYYYMMDD_HHmmss", wib, "20261224_232405"},
		{"DD-MM-YYYY_HH-mm-ss", wib, "24-12-2026_23-24-05"},
		{"YYYYMMDD-HHmmss", time.UTC, "20261224-162405"},
		{"YYMMDD", wib, "261224"},
	}
	for _, tc := range cases {
		got, err := FormatTimestamp(tc.format, tc.loc, utc)
		if err != nil {
			t.Fatalf("format %q: unexpected error: %v", tc.format, err)
		}
		if got != tc.want {
			t.Fatalf("format %q loc %s: got %q, want %q", tc.format, tc.loc, got, tc.want)
		}
		if strings.Contains(got, "/") {
			t.Fatalf("timestamp contains slash: %q", got)
		}
	}
}

func TestValidateTimestampFormat(t *testing.T) {
	for _, ok := range []string{"", "YYYYMMDD-HHmmss", "YYYY-MM-DD_HH-mm-ss", "backup-YYYYDD"} {
		if err := ValidateTimestampFormat(ok); err != nil {
			t.Fatalf("format %q should be valid, got %v", ok, err)
		}
	}
	for _, bad := range []string{"../../etc", "YYYY/MM/DD", "YYYY MM DD", "static", "YYYY:HH", strings.Repeat("Y", 65)} {
		if err := ValidateTimestampFormat(bad); err == nil {
			t.Fatalf("format %q should be invalid", bad)
		}
	}
}

func TestLoadBackupLocation(t *testing.T) {
	loc, err := LoadBackupLocation("")
	if err != nil {
		t.Fatalf("empty timezone should default: %v", err)
	}
	if loc.String() != DefaultTimezone {
		t.Fatalf("default location = %q, want %q", loc.String(), DefaultTimezone)
	}
	if loc, err := LoadBackupLocation("UTC"); err != nil || loc.String() != "UTC" {
		t.Fatalf("UTC lookup failed: %v", err)
	}
	if _, err := LoadBackupLocation("Mars/Olympus"); err == nil {
		t.Fatal("expected error for unknown timezone")
	}
}
