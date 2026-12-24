package backup

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gobackup-web/internal/models"
)

func TestParseExcludedDataTables(t *testing.T) {
	cfg := &models.MySQLConfig{
		Database:          "appdb",
		ExcludeDataTables: []string{"metrics", "appdb.logs, other.audit"},
	}
	got, err := parseExcludedDataTables(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []excludedTable{
		{DB: "appdb", Table: "metrics"},
		{DB: "appdb", Table: "logs"},
		{DB: "other", Table: "audit"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("entry %d: got %v, want %v", i, got[i], want[i])
		}
	}

	if _, err := parseExcludedDataTables(&models.MySQLConfig{
		Database:          "*",
		ExcludeDataTables: []string{"metrics"},
	}); err == nil {
		t.Fatal("expected error when database is not a single db and entry lacks db prefix")
	}

	if _, err := parseExcludedDataTables(&models.MySQLConfig{
		Database:          "appdb",
		ExcludeDataTables: []string{"bad;table"},
	}); err == nil {
		t.Fatal("expected error for invalid identifier")
	}
}

func TestMySQLSchemaFilter(t *testing.T) {
	got, err := mysqlSchemaFilter("appdb")
	if err != nil {
		t.Fatal(err)
	}
	if got != "AND table_schema IN ('appdb')" {
		t.Fatalf("unexpected filter: %q", got)
	}
	got, err = mysqlSchemaFilter("*")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "NOT IN ('information_schema','mysql','performance_schema','sys')") {
		t.Fatalf("unexpected all-db filter: %q", got)
	}
	if _, err := mysqlSchemaFilter("bad;db"); err == nil {
		t.Fatal("expected invalid database error")
	}
}

func TestListMySQLTables(t *testing.T) {
	binDir := t.TempDir()
	script := `#!/bin/sh
printf 'appdb\tusers\t12\t4096\nappdb\trouter_interface_metrics\t10561893\t1395864371\n'
`
	if err := os.WriteFile(filepath.Join(binDir, "mysql"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	tables, err := ListMySQLTables(t.Context(), &models.MySQLConfig{
		Host:     "127.0.0.1",
		Port:     3306,
		User:     "root",
		Password: "secret",
		Database: "appdb",
	})
	if err != nil {
		t.Fatalf("ListMySQLTables failed: %v", err)
	}
	if len(tables) != 2 {
		t.Fatalf("got %d tables, want 2: %+v", len(tables), tables)
	}
	if tables[1].Table != "router_interface_metrics" || tables[1].Rows != 10561893 || tables[1].SizeBytes != 1395864371 {
		t.Fatalf("unexpected second table: %+v", tables[1])
	}
}

func TestDumpMySQLExcludesTableData(t *testing.T) {
	binDir := t.TempDir()
	logPath := filepath.Join(binDir, "args.log")
	script := `#!/bin/sh
echo "CALL $*" >> "$FAKE_DUMP_LOG"
case " $* " in
  *" --no-data "*) echo "CREATE TABLE schema_only_metrics (id INT);" ;;
  *) echo "CREATE TABLE main_table (id INT); INSERT INTO main_table VALUES (1);" ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "mysqldump"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_DUMP_LOG", logPath)

	cfg := &models.MySQLConfig{
		Host:              "127.0.0.1",
		Port:              3306,
		User:              "root",
		Password:          "secret",
		Database:          "appdb",
		Triggers:          true,
		ExcludeDataTables: []string{"metrics"},
	}
	outPath, name, _, err := DumpMySQL(t.Context(), "demo", cfg, t.TempDir(), "20261224-000000")
	if err != nil {
		t.Fatalf("DumpMySQL failed: %v", err)
	}
	defer os.Remove(outPath)
	if name != "demo-mysql-20261224-000000.sql.gz" {
		t.Fatalf("unexpected filename: %s", name)
	}

	f, err := os.Open(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if !strings.Contains(content, "main_table") {
		t.Fatalf("main dump missing: %s", content)
	}
	if !strings.Contains(content, "schema_only_metrics") {
		t.Fatalf("schema-only dump missing: %s", content)
	}

	logRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(logRaw)), "\n")
	if len(calls) < 2 {
		t.Fatalf("expected 2 mysqldump calls, got: %q", string(logRaw))
	}
	var mainCall, schemaCall string
	for _, line := range calls {
		if strings.Contains(line, "--ignore-table") {
			mainCall = line
		}
		if strings.Contains(line, "--no-data") {
			schemaCall = line
		}
	}
	if !strings.Contains(mainCall, "--ignore-table=appdb.metrics") {
		t.Fatalf("main call missing --ignore-table: %q", mainCall)
	}
	if strings.Contains(mainCall, "--no-data") {
		t.Fatalf("main call should not have --no-data: %q", mainCall)
	}
	if schemaCall == "" || !strings.Contains(schemaCall, "appdb") || !strings.Contains(schemaCall, "metrics") {
		t.Fatalf("schema call malformed: %q", schemaCall)
	}
}
