package backup

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	DefaultTimestampFormat = "YYYYMMDD-HHmmss"
	DefaultTimezone        = "Asia/Jakarta"
)

var timestampTokens = []struct{ token, layout string }{
	{"YYYY", "2006"},
	{"YY", "06"},
	{"MM", "01"},
	{"DD", "02"},
	{"HH", "15"},
	{"mm", "04"},
	{"ss", "05"},
}

// resolveBackupTimestamp falls back to the legacy filename timestamp when caller passes none.
func resolveBackupTimestamp(ts string) string {
	if strings.TrimSpace(ts) == "" {
		return time.Now().Format("20060102-150405")
	}
	return strings.TrimSpace(ts)
}

// LoadBackupLocation resolves an IANA timezone name, defaulting to Asia/Jakarta.
func LoadBackupLocation(tz string) (*time.Location, error) {
	name := strings.TrimSpace(tz)
	if name == "" {
		name = DefaultTimezone
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("timezone tidak dikenal: %s", name)
	}
	return loc, nil
}

// ValidateTimezone checks that tz is an empty string (default) or a known IANA timezone.
func ValidateTimezone(tz string) error {
	_, err := LoadBackupLocation(tz)
	return err
}

// ValidateTimestampFormat checks that format is filename-safe and contains at least one time token.
func ValidateTimestampFormat(format string) error {
	f := strings.TrimSpace(format)
	if f == "" {
		return nil
	}
	if len(f) > 64 {
		return fmt.Errorf("format terlalu panjang (maks 64 karakter)")
	}
	for _, r := range f {
		allowed := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if !allowed {
			return fmt.Errorf("karakter %q tidak diizinkan (hanya huruf, angka, titik, minus, underscore)", r)
		}
	}
	for _, tk := range timestampTokens {
		if strings.Contains(f, tk.token) {
			return nil
		}
	}
	return fmt.Errorf("format harus memuat minimal satu token waktu (YYYY, YY, MM, DD, HH, mm, ss)")
}

// FormatTimestamp renders t in loc using user tokens (YYYY, YY, MM, DD, HH, mm, ss).
func FormatTimestamp(format string, loc *time.Location, t time.Time) (string, error) {
	if loc == nil {
		loc = time.Local
	}
	f := strings.TrimSpace(format)
	if f == "" {
		f = DefaultTimestampFormat
	}
	if err := ValidateTimestampFormat(f); err != nil {
		return "", err
	}
	tt := t.In(loc)
	replacer := strings.NewReplacer(
		"YYYY", tt.Format("2006"),
		"YY", tt.Format("06"),
		"MM", tt.Format("01"),
		"DD", tt.Format("02"),
		"HH", tt.Format("15"),
		"mm", tt.Format("04"),
		"ss", tt.Format("05"),
	)
	out := strings.TrimSpace(replacer.Replace(f))
	if out == "" {
		return "", fmt.Errorf("format timestamp menghasilkan nama kosong")
	}
	return out, nil
}
