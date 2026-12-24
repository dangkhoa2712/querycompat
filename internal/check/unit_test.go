package check

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	q := Query{Name: "Q"}
	col := func(name, typ string, notNull bool) Column {
		return Column{Name: name, Type: typ, FromTable: true, NotNull: notNull}
	}
	tests := []struct {
		name          string
		base, head    *Shape
		baseErr       error
		headErr       error
		wantSeverity  []Severity
		wantSubstring string
	}{
		{
			name: "same shape",
			base: &Shape{Params: []string{"bigint"}, Columns: []Column{col("id", "bigint", true)}},
			head: &Shape{Params: []string{"bigint"}, Columns: []Column{col("id", "bigint", true)}},
		},
		{
			name:          "rejected on head",
			base:          &Shape{},
			headErr:       errors.New(`column "email" does not exist`),
			wantSeverity:  []Severity{Error},
			wantSubstring: `fails on the new schema: column "email" does not exist`,
		},
		{
			name:          "rejected on base too",
			baseErr:       errors.New("syntax error"),
			headErr:       errors.New("syntax error"),
			wantSeverity:  []Severity{Note},
			wantSubstring: "not checked",
		},
		{
			name:          "column type",
			base:          &Shape{Columns: []Column{col("age", "text", false)}},
			head:          &Shape{Columns: []Column{col("age", "integer", false)}},
			wantSeverity:  []Severity{Error},
			wantSubstring: `result column "age" changes type from text to integer`,
		},
		{
			name:          "parameter type",
			base:          &Shape{Params: []string{"text"}},
			head:          &Shape{Params: []string{"integer"}},
			wantSeverity:  []Severity{Error},
			wantSubstring: "parameter $1 changes type from text to integer",
		},
		{
			name:          "column count",
			base:          &Shape{Columns: []Column{col("a", "text", true)}},
			head:          &Shape{Columns: []Column{col("a", "text", true), col("b", "text", true)}},
			wantSeverity:  []Severity{Error},
			wantSubstring: "returns 2 column(s) on the new schema, 1 before",
		},
		{
			name:          "column renamed",
			base:          &Shape{Columns: []Column{col("a", "text", true)}},
			head:          &Shape{Columns: []Column{col("b", "text", true)}},
			wantSeverity:  []Severity{Error},
			wantSubstring: `result column 1 is "b" on the new schema, "a" before`,
		},
		{
			name:          "became nullable",
			base:          &Shape{Columns: []Column{col("name", "text", true)}},
			head:          &Shape{Columns: []Column{col("name", "text", false)}},
			wantSeverity:  []Severity{Warning},
			wantSubstring: "no longer NOT NULL",
		},
		{
			name: "became not null is fine",
			base: &Shape{Columns: []Column{col("name", "text", false)}},
			head: &Shape{Columns: []Column{col("name", "text", true)}},
		},
		{
			name: "expression columns carry no nullability",
			base: &Shape{Columns: []Column{{Name: "count", Type: "bigint"}}},
			head: &Shape{Columns: []Column{{Name: "count", Type: "bigint"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := compare(q, tt.base, tt.baseErr, tt.head, tt.headErr)
			if len(got) != len(tt.wantSeverity) {
				t.Fatalf("got %d findings %v, want %d", len(got), got, len(tt.wantSeverity))
			}
			for i, f := range got {
				if f.Severity != tt.wantSeverity[i] {
					t.Errorf("finding %d: severity %v, want %v", i, f.Severity, tt.wantSeverity[i])
				}
			}
			if tt.wantSubstring != "" && !strings.Contains(got[0].Message, tt.wantSubstring) {
				t.Errorf("message %q does not contain %q", got[0].Message, tt.wantSubstring)
			}
		})
	}
}

func TestUpSection(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain file", "CREATE TABLE a ();\n", "CREATE TABLE a ();\n"},
		{"goose", "-- +goose Up\nCREATE TABLE a ();\n-- +goose Down\nDROP TABLE a;\n", "CREATE TABLE a ();\n"},
		{"goose statement markers stay as comments",
			"-- +goose Up\n-- +goose StatementBegin\nSELECT 1;\n-- +goose StatementEnd\n",
			"-- +goose StatementBegin\nSELECT 1;\n-- +goose StatementEnd\n"},
		{"dbmate", "-- migrate:up\nCREATE TABLE a ();\n\n-- migrate:down\nDROP TABLE a;\n", "CREATE TABLE a ();\n\n"},
		{"sql-migrate", "-- +migrate Up\nCREATE TABLE a ();\n-- +migrate Down\nDROP TABLE a;\n", "CREATE TABLE a ();\n"},
		{"tern", "CREATE TABLE a ();\n---- create above / drop below ----\nDROP TABLE a;\n", "CREATE TABLE a ();\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := upSection(tt.in); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	cfg, err := LoadConfig(write("a.yaml", `
version: "2"
sql:
  - engine: postgresql
    schema: migrations
    queries: [q1.sql, q2.sql]
  - engine: mysql
    schema: [a.sql]
    queries: other
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Blocks) != 2 || cfg.Blocks[0].Schema[0] != "migrations" || len(cfg.Blocks[0].Queries) != 2 || cfg.Blocks[1].Queries[0] != "other" {
		t.Errorf("unexpected config: %+v", cfg)
	}
	if cfg.Dir != dir {
		t.Errorf("Dir = %q, want %q", cfg.Dir, dir)
	}

	if _, err := LoadConfig(write("b.json", `{"version": "2", "sql": [{"engine": "postgresql", "schema": "s.sql", "queries": "q.sql"}]}`)); err != nil {
		t.Errorf("JSON configuration: %v", err)
	}
	if _, err := LoadConfig(write("v1.yaml", "version: \"1\"\npackages:\n  - path: db\n")); err == nil || !strings.Contains(err.Error(), "version 1 is not supported") {
		t.Errorf("version 1: got %v", err)
	}
	if _, err := LoadConfig(write("empty.yaml", "version: \"2\"\n")); err == nil {
		t.Error("configuration without sql entries: want an error")
	}
}

func TestGitHubEscaping(t *testing.T) {
	res := &Result{Checked: 1, Findings: []Finding{{
		Severity: Error,
		Query:    Query{Name: "Get:One", File: "db/a,b.sql", Line: 3},
		Message:  "50% broken\nsecond line",
	}}}
	var buf bytes.Buffer
	WriteGitHub(&buf, res, "origin/main")
	want := "::error file=db/a%2Cb.sql,title=querycompat%3A Get%3AOne,line=3::50%25 broken%0Asecond line\n"
	if !strings.HasPrefix(buf.String(), want) {
		t.Errorf("got  %q\nwant prefix %q", buf.String(), want)
	}
}

func TestExtractTarStaysInside(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(hdr *tar.Header, body string) {
		hdr.Size = int64(len(body))
		hdr.Mode = 0o644
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	add(&tar.Header{Name: "ok/file.sql", Typeflag: tar.TypeReg}, "SELECT 1;")
	add(&tar.Header{Name: "../escape.sql", Typeflag: tar.TypeReg}, "bad")
	add(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, "")
	tw.Close()

	parent := t.TempDir()
	dest := filepath.Join(parent, "dest")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := extractTar(&buf, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "ok", "file.sql")); err != nil {
		t.Errorf("regular file not extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "escape.sql")); err == nil {
		t.Error("a file was written outside the destination")
	}
	if _, err := os.Lstat(filepath.Join(dest, "link")); err == nil {
		t.Error("a symbolic link was extracted")
	}
}

func TestPlural(t *testing.T) {
	for in, want := range map[int]string{0: "0 queries", 1: "1 query", 2: "2 queries"} {
		if got := plural(in, "query"); got != want {
			t.Errorf("plural(%d) = %q, want %q", in, got, want)
		}
	}
}
