// Package check finds sqlc queries of a base revision that stop working, or
// change shape, once the schema migrations of the working tree are applied.
package check

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Options says what to compare and where to do the work.
type Options struct {
	// Dir is the project root of the new code. Defaults to ".".
	Dir string
	// Config is the sqlc configuration file, relative to Dir. Found
	// automatically when empty.
	Config string
	// Base is the git revision holding the deployed code.
	Base string
	// BaseDir is a directory holding the deployed code. When set, Base is not
	// used and git is not needed.
	BaseDir string
	// DatabaseURL points at a PostgreSQL server where querycompat may create
	// and drop its own scratch databases.
	DatabaseURL string
	// Sqlc is the sqlc binary to run. Defaults to "sqlc".
	Sqlc string
}

// Result is the outcome of a run.
type Result struct {
	// Checked is the number of base queries compared on both schemas.
	Checked int
	// Unchanged is true when no schema differs from the base, so nothing
	// needed checking.
	Unchanged bool
	Findings  []Finding
	// Notes are remarks that belong to no particular query.
	Notes []string
}

// Count returns the number of findings of the given severity.
func (r *Result) Count(s Severity) int {
	n := 0
	for _, f := range r.Findings {
		if f.Severity == s {
			n++
		}
	}
	return n
}

// Run performs the check.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if opts.Dir == "" {
		opts.Dir = "."
	}
	if opts.Sqlc == "" {
		opts.Sqlc = "sqlc"
	}
	headRoot, err := filepath.Abs(opts.Dir)
	if err != nil {
		return nil, err
	}

	var baseRoot, prefix string
	if opts.BaseDir != "" {
		if baseRoot, err = filepath.Abs(opts.BaseDir); err != nil {
			return nil, err
		}
	} else {
		tmp, err := os.MkdirTemp("", "querycompat-base-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		if prefix, err = exportTree(ctx, headRoot, opts.Base, tmp); err != nil {
			return nil, err
		}
		baseRoot = filepath.Join(tmp, prefix)
	}

	res := &Result{}
	configRel := opts.Config
	if configRel == "" {
		if configRel, err = FindConfig(headRoot); err != nil {
			if configRel, err = FindConfig(baseRoot); err != nil {
				return nil, fmt.Errorf("no sqlc configuration found in %s; pass --config", headRoot)
			}
		}
	}
	baseCfg, err := LoadConfig(filepath.Join(baseRoot, configRel))
	if errors.Is(err, fs.ErrNotExist) {
		res.Unchanged = true
		res.Notes = append(res.Notes, "the base has no "+filepath.ToSlash(configRel)+", so there are no deployed queries to check")
		return res, nil
	}
	if err != nil {
		return nil, fmt.Errorf("base: %w", err)
	}
	headCfg, err := LoadConfig(filepath.Join(headRoot, configRel))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	headDir := filepath.Join(headRoot, filepath.Dir(configRel))

	// Decide which blocks have a schema change worth a database.
	type job struct {
		index      int
		headSchema []string
	}
	var jobs []job
	for i, b := range baseCfg.Blocks {
		if !isPostgres(b.Engine) {
			res.Notes = append(res.Notes, fmt.Sprintf("sql entry %d uses engine %q; only postgresql is checked", i+1, b.Engine))
			continue
		}
		headSchema := matchingSchema(headCfg, i, b)
		baseFP, err := schemaFingerprint(baseCfg.Dir, b.Schema)
		if err != nil {
			return nil, fmt.Errorf("base schema: %w", err)
		}
		headFP, err := schemaFingerprint(headDir, headSchema)
		if err != nil {
			return nil, fmt.Errorf("schema of the new code: %w", err)
		}
		if baseFP != headFP {
			jobs = append(jobs, job{index: i, headSchema: headSchema})
		}
	}
	if len(jobs) == 0 {
		res.Unchanged = true
		return res, nil
	}
	if opts.DatabaseURL == "" {
		return nil, errors.New("the schema changed, so a PostgreSQL server is needed: set --database-url or QUERYCOMPAT_DATABASE_URL")
	}

	queries, err := compileQueries(ctx, opts.Sqlc, baseCfg, baseRoot)
	if err != nil {
		return nil, err
	}

	adminCfg, err := pgx.ParseConfig(opts.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("database URL: %w", err)
	}
	scratch, err := newScratch(ctx, adminCfg)
	if err != nil {
		return nil, fmt.Errorf("connecting to PostgreSQL: %w", err)
	}
	defer scratch.cleanup()

	for _, j := range jobs {
		b := baseCfg.Blocks[j.index]
		baseDB, err := scratch.create(ctx)
		if err != nil {
			return nil, err
		}
		headDB, err := scratch.create(ctx)
		if err != nil {
			return nil, err
		}
		notes, err := applySchema(ctx, baseDB, baseCfg.Dir, b.Schema)
		if err != nil {
			return nil, fmt.Errorf("building the base schema: %w", err)
		}
		res.Notes = append(res.Notes, notes...)
		notes, err = applySchema(ctx, headDB, headDir, j.headSchema)
		if err != nil {
			return nil, fmt.Errorf("applying the new migrations: %w", err)
		}
		res.Notes = append(res.Notes, notes...)

		findings, err := checkQueries(ctx, baseDB, headDB, queries[j.index], prefix)
		if err != nil {
			return nil, err
		}
		res.Checked += len(queries[j.index])
		res.Findings = append(res.Findings, findings...)
	}

	slices.Sort(res.Notes)
	res.Notes = slices.Compact(res.Notes)
	sort.SliceStable(res.Findings, func(a, b int) bool {
		fa, fb := res.Findings[a], res.Findings[b]
		if fa.Query.File != fb.Query.File {
			return fa.Query.File < fb.Query.File
		}
		return fa.Query.Line < fb.Query.Line
	})
	return res, nil
}

// matchingSchema picks the schema paths of the new code that correspond to a
// base block: the block with the same queries, else the block at the same
// position, else the base block's own paths.
func matchingSchema(head *Config, index int, base Block) []string {
	if head == nil {
		return base.Schema
	}
	for _, b := range head.Blocks {
		if isPostgres(b.Engine) && slices.Equal(b.Queries, base.Queries) {
			return b.Schema
		}
	}
	if index < len(head.Blocks) && isPostgres(head.Blocks[index].Engine) {
		return head.Blocks[index].Schema
	}
	return base.Schema
}

// checkQueries prepares every query on both databases and compares the results.
func checkQueries(ctx context.Context, baseDB, headDB *pgx.ConnConfig, queries []Query, prefix string) ([]Finding, error) {
	baseDesc, err := newDescriber(ctx, baseDB)
	if err != nil {
		return nil, err
	}
	defer baseDesc.close(ctx)
	headDesc, err := newDescriber(ctx, headDB)
	if err != nil {
		return nil, err
	}
	defer headDesc.close(ctx)

	var findings []Finding
	for _, q := range queries {
		if prefix != "" {
			q.File = path.Join(filepath.ToSlash(prefix), q.File)
		}
		baseShape, baseErr, err := describeOn(ctx, baseDesc, q)
		if err != nil {
			return nil, err
		}
		headShape, headErr, err := describeOn(ctx, headDesc, q)
		if err != nil {
			return nil, err
		}
		findings = append(findings, compare(q, baseShape, baseErr, headShape, headErr)...)
	}
	return findings, nil
}

// describeOn separates the database refusing a query (second result) from the
// check itself failing (third result).
func describeOn(ctx context.Context, d *describer, q Query) (*Shape, error, error) {
	shape, err := d.describe(ctx, q.Text)
	if err == nil {
		return shape, nil, nil
	}
	if pgErr, ok := rejected(err); ok {
		return nil, errors.New(pgErr.Message), nil
	}
	return nil, nil, fmt.Errorf("preparing %s: %w", q.Name, err)
}

// scratch creates throwaway databases and removes them afterwards.
type scratch struct {
	adminCfg *pgx.ConnConfig
	admin    *pgx.Conn
	run      string
	names    []string
}

func newScratch(ctx context.Context, adminCfg *pgx.ConnConfig) (*scratch, error) {
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	return &scratch{adminCfg: adminCfg, admin: admin, run: hex.EncodeToString(buf)}, nil
}

func (s *scratch) create(ctx context.Context) (*pgx.ConnConfig, error) {
	name := fmt.Sprintf("querycompat_%s_%d", s.run, len(s.names))
	if _, err := s.admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		return nil, fmt.Errorf("creating a scratch database: %w", err)
	}
	s.names = append(s.names, name)
	cfg := s.adminCfg.Copy()
	cfg.Database = name
	return cfg, nil
}

// cleanup drops the scratch databases. It runs even when the check was
// cancelled, so it does not use the caller's context.
func (s *scratch) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, name := range s.names {
		s.admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	}
	s.admin.Close(ctx)
}

// plural formats a count with its noun.
func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	if strings.HasSuffix(noun, "y") {
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(noun, "y"))
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
