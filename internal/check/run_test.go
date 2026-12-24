package check

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The tests below need a PostgreSQL server and the sqlc binary:
//
//	QUERYCOMPAT_TEST_DATABASE_URL=postgres://localhost:5432/postgres go test ./...
//
// They are skipped when either is missing.
func testDatabaseURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("QUERYCOMPAT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("QUERYCOMPAT_TEST_DATABASE_URL is not set")
	}
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("sqlc is not installed")
	}
	return url
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// byQuery indexes findings by query name, failing on a query with more than one.
func byQuery(t *testing.T, res *Result) map[string]Finding {
	t.Helper()
	out := map[string]Finding{}
	for _, f := range res.Findings {
		if _, dup := out[f.Query.Name]; dup {
			t.Errorf("more than one finding for %s", f.Query.Name)
		}
		out[f.Query.Name] = f
	}
	return out
}

type want struct {
	severity Severity
	message  string
}

func assertFindings(t *testing.T, res *Result, wants map[string]want) {
	t.Helper()
	got := byQuery(t, res)
	for name, w := range wants {
		f, ok := got[name]
		if !ok {
			t.Errorf("%s: no finding, want %v %q", name, w.severity, w.message)
			continue
		}
		if f.Severity != w.severity || !strings.Contains(f.Message, w.message) {
			t.Errorf("%s: got %v %q, want %v containing %q", name, f.Severity, f.Message, w.severity, w.message)
		}
	}
	for name, f := range got {
		if _, ok := wants[name]; !ok {
			t.Errorf("%s: unexpected finding %v %q", name, f.Severity, f.Message)
		}
	}
}

var usersWants = map[string]want{
	"GetUserEmail": {Error, `fails on the new schema: column "email" does not exist`},
	"ListUsers":    {Error, `fails on the new schema: column "email" does not exist`},
	"GetUserAge":   {Error, `result column "age" changes type from text to integer`},
	"GetUserName":  {Warning, `result column "name" is no longer NOT NULL`},
	"FindByAge":    {Error, "parameter $1 changes type from text to integer"},
}

func scratchDatabases(t *testing.T, url string) int {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_database WHERE datname LIKE 'querycompat\_%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRunBaseDir(t *testing.T) {
	url := testDatabaseURL(t)
	tmp := t.TempDir()
	base, head := filepath.Join(tmp, "base"), filepath.Join(tmp, "head")
	copyTree(t, "testdata/users/base", base)
	copyTree(t, "testdata/users/head", head)

	res, err := Run(context.Background(), Options{Dir: head, BaseDir: base, DatabaseURL: url})
	if err != nil {
		t.Fatal(err)
	}
	if res.Unchanged {
		t.Fatal("schema reported as unchanged")
	}
	if res.Checked != 7 {
		t.Errorf("checked %d queries, want 7", res.Checked)
	}
	assertFindings(t, res, usersWants)

	if f := byQuery(t, res)["GetUserAge"]; f.Query.File != "db/queries/users.sql" || f.Query.Line != 7 {
		t.Errorf("GetUserAge reported at %s:%d, want db/queries/users.sql:7", f.Query.File, f.Query.Line)
	}
	for _, leftover := range []string{exportConfigName, exportDirName} {
		if _, err := os.Stat(filepath.Join(base, leftover)); err == nil {
			t.Errorf("%s was left behind in the base directory", leftover)
		}
	}
	if n := scratchDatabases(t, url); n != 0 {
		t.Errorf("%d scratch database(s) left behind", n)
	}
}

func TestRunGitRevisionInSubdirectory(t *testing.T) {
	url := testDatabaseURL(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	project := filepath.Join(repo, "services", "api")
	copyTree(t, "testdata/users/base", project)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-q", "-m", "base")
	migration, err := os.ReadFile("testdata/users/head/db/migrations/00002_tidy_users.sql")
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, project, map[string]string{"db/migrations/00002_tidy_users.sql": string(migration)})

	res, err := Run(context.Background(), Options{Dir: project, Base: "main", DatabaseURL: url})
	if err != nil {
		t.Fatal(err)
	}
	assertFindings(t, res, usersWants)
	if f := byQuery(t, res)["GetUserEmail"]; f.Query.File != "services/api/db/queries/users.sql" || f.Query.Line != 1 {
		t.Errorf("GetUserEmail reported at %s:%d, want services/api/db/queries/users.sql:1", f.Query.File, f.Query.Line)
	}

	if _, err := Run(context.Background(), Options{Dir: project, Base: "no-such-branch", DatabaseURL: url}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("unknown revision: got %v", err)
	}
}

func TestRunUnchangedSchemaNeedsNoDatabase(t *testing.T) {
	tmp := t.TempDir()
	base, head := filepath.Join(tmp, "base"), filepath.Join(tmp, "head")
	copyTree(t, "testdata/users/base", base)
	copyTree(t, "testdata/users/base", head)
	// Only the queries differ; the deployed ones are not affected by that.
	writeFiles(t, head, map[string]string{"db/queries/users.sql": "-- name: CountUsers :one\nSELECT count(*) FROM users;\n"})

	res, err := Run(context.Background(), Options{Dir: head, BaseDir: base, Sqlc: "sqlc-is-not-needed"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Unchanged || len(res.Findings) != 0 {
		t.Errorf("got %+v, want an unchanged result", res)
	}
}

func TestRunSchemaChangedWithoutDatabase(t *testing.T) {
	tmp := t.TempDir()
	base, head := filepath.Join(tmp, "base"), filepath.Join(tmp, "head")
	copyTree(t, "testdata/users/base", base)
	copyTree(t, "testdata/users/head", head)
	_, err := Run(context.Background(), Options{Dir: head, BaseDir: base})
	if err == nil || !strings.Contains(err.Error(), "--database-url") {
		t.Errorf("got %v, want an error asking for --database-url", err)
	}
}

func TestRunPlainSchemaFile(t *testing.T) {
	url := testDatabaseURL(t)
	tmp := t.TempDir()
	base, head := filepath.Join(tmp, "base"), filepath.Join(tmp, "head")
	config := "version: \"2\"\nsql:\n  - engine: postgresql\n    schema: schema.sql\n    queries: query.sql\n    gen:\n      go:\n        package: db\n        out: db\n"
	queries := "-- name: GetTotal :one\nSELECT total FROM orders WHERE id = $1;\n\n-- name: GetNote :one\nSELECT note FROM orders WHERE id = $1;\n"
	writeFiles(t, base, map[string]string{
		"sqlc.yaml":  config,
		"query.sql":  queries,
		"schema.sql": "CREATE TABLE orders (id bigint PRIMARY KEY, total integer NOT NULL, note text);\n",
	})
	writeFiles(t, head, map[string]string{
		"sqlc.yaml":  config,
		"query.sql":  queries,
		"schema.sql": "CREATE TABLE orders (id bigint PRIMARY KEY, total numeric(12,2) NOT NULL, note text);\n",
	})

	res, err := Run(context.Background(), Options{Dir: head, BaseDir: base, DatabaseURL: url})
	if err != nil {
		t.Fatal(err)
	}
	if res.Checked != 2 {
		t.Errorf("checked %d queries, want 2", res.Checked)
	}
	assertFindings(t, res, map[string]want{
		"GetTotal": {Error, `result column "total" changes type from integer to numeric`},
	})
}

func TestRunBrokenMigrationIsAToolError(t *testing.T) {
	url := testDatabaseURL(t)
	tmp := t.TempDir()
	base, head := filepath.Join(tmp, "base"), filepath.Join(tmp, "head")
	copyTree(t, "testdata/users/base", base)
	copyTree(t, "testdata/users/base", head)
	writeFiles(t, head, map[string]string{"db/migrations/00002_bad.sql": "-- +goose Up\nALTER TABLE no_such_table ADD COLUMN a int;\n"})

	_, err := Run(context.Background(), Options{Dir: head, BaseDir: base, DatabaseURL: url})
	if err == nil || !strings.Contains(err.Error(), "applying the new migrations") {
		t.Errorf("got %v, want an error about applying the new migrations", err)
	}
	if n := scratchDatabases(t, url); n != 0 {
		t.Errorf("%d scratch database(s) left behind", n)
	}
}
