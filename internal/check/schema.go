package check

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// schemaFiles lists the regular files that make up a schema: the path itself
// if it is a file, or the files directly inside it if it is a directory.
func schemaFiles(dir string, paths []string) ([]string, error) {
	var files []string
	for _, p := range paths {
		full := filepath.Join(dir, p)
		info, err := os.Stat(full)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			files = append(files, full)
			continue
		}
		entries, err := os.ReadDir(full)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.Type()&fs.ModeType == 0 {
				files = append(files, filepath.Join(full, e.Name()))
			}
		}
	}
	sort.Strings(files)
	return files, nil
}

// schemaFingerprint identifies the contents of a schema, so an unchanged
// schema can be skipped without touching the database.
func schemaFingerprint(dir string, paths []string) (string, error) {
	files, err := schemaFiles(dir, paths)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		rel, _ := filepath.Rel(dir, f)
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), len(data))
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// applySchema builds the schema described by paths in the database connCfg
// points at. Directories of goose migrations are run by goose itself; other
// SQL files are executed in name order. It returns notes about anything it
// had to leave out.
func applySchema(ctx context.Context, connCfg *pgx.ConnConfig, dir string, paths []string) ([]string, error) {
	var notes []string
	for i, p := range paths {
		full := filepath.Join(dir, p)
		info, err := os.Stat(full)
		if err != nil {
			return notes, err
		}
		if info.IsDir() && isGooseDir(full) {
			n, err := applyGoose(ctx, connCfg, full, fmt.Sprintf("querycompat_goose_%d", i))
			notes = append(notes, n...)
			if err != nil {
				return notes, fmt.Errorf("%s: %w", p, err)
			}
			continue
		}
		if err := applyPlain(ctx, connCfg, full); err != nil {
			return notes, fmt.Errorf("%s: %w", p, err)
		}
	}
	return notes, nil
}

func isGooseDir(dir string) bool {
	for _, f := range sqlFiles(dir) {
		data, err := os.ReadFile(f)
		if err == nil && strings.Contains(string(data), "+goose Up") {
			return true
		}
	}
	return false
}

// sqlOnlyFS hides everything but .sql files from goose. Go migrations cannot
// be run from here, and goose refuses a directory with unregistered ones.
type sqlOnlyFS struct{ fs.FS }

func (f sqlOnlyFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.FS, name)
	if err != nil {
		return nil, err
	}
	kept := entries[:0]
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".sql") {
			kept = append(kept, e)
		}
	}
	return kept, nil
}

func applyGoose(ctx context.Context, connCfg *pgx.ConnConfig, dir, table string) ([]string, error) {
	var notes []string
	if goFiles, _ := filepath.Glob(filepath.Join(dir, "*.go")); len(goFiles) > 0 {
		notes = append(notes, fmt.Sprintf("%d Go migration(s) in %s were not run; only SQL migrations are supported", len(goFiles), filepath.Base(dir)))
	}
	db := stdlib.OpenDB(*connCfg)
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, sqlOnlyFS{os.DirFS(dir)},
		goose.WithTableName(table), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		if errors.Is(err, goose.ErrNoMigrations) {
			return notes, nil
		}
		return notes, err
	}
	if _, err := provider.Up(ctx); err != nil {
		return notes, err
	}
	return notes, nil
}

// applyPlain executes SQL files that goose does not manage: a plain schema
// file, or migrations written for another tool.
func applyPlain(ctx context.Context, connCfg *pgx.ConnConfig, path string) error {
	conn, err := pgx.ConnectConfig(ctx, connCfg)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	for _, f := range sqlFiles(path) {
		if strings.HasSuffix(f, ".down.sql") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		sql := upSection(string(data))
		if strings.TrimSpace(sql) == "" {
			continue
		}
		if _, err := conn.PgConn().Exec(ctx, sql).ReadAll(); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
	}
	return nil
}

// Markers that migration tools use to separate the "up" part of a file from
// the "down" part.
var (
	upMarkers   = []string{"-- +goose Up", "-- +migrate Up", "-- migrate:up"}
	downMarkers = []string{"-- +goose Down", "-- +migrate Down", "-- migrate:down", "---- create above / drop below ----"}
)

// upSection returns the part of a migration file that moves the schema
// forward. A file without markers is returned whole.
func upSection(content string) string {
	var b strings.Builder
	for _, line := range strings.SplitAfter(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if hasAnyPrefix(trimmed, downMarkers) {
			break
		}
		if hasAnyPrefix(trimmed, upMarkers) {
			b.Reset()
			continue
		}
		b.WriteString(line)
	}
	return b.String()
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
