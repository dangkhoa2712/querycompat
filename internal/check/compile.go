package check

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Query is one sqlc query as compiled at the base revision.
type Query struct {
	Name string
	Cmd  string
	// Text is the SQL sqlc sends to the database, with sqlc macros expanded.
	Text string
	// File is the query file, relative to the project root, with forward
	// slashes. Line is the line of its "-- name:" comment, or 0 if unknown.
	File string
	Line int
}

type exportFile struct {
	Queries []struct {
		Name     string `json:"name"`
		Cmd      string `json:"cmd"`
		Text     string `json:"text"`
		Filename string `json:"filename"`
	} `json:"queries"`
}

// compileQueries asks sqlc for the compiled queries of every PostgreSQL block
// in cfg. The result has one entry per block of cfg; skipped blocks are nil.
// root is the project root that File paths are made relative to.
func compileQueries(ctx context.Context, sqlcBin string, cfg *Config, root string) ([][]Query, error) {
	name, files, err := writeExportConfig(cfg)
	if err != nil {
		return nil, err
	}
	result := make([][]Query, len(cfg.Blocks))
	if name == "" {
		return result, nil
	}
	defer os.Remove(name)
	defer os.RemoveAll(filepath.Join(cfg.Dir, exportDirName))
	cmd := exec.CommandContext(ctx, sqlcBin, "generate", "-f", filepath.Base(name))
	cmd.Dir = cfg.Dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return nil, fmt.Errorf("running %s: %w", sqlcBin, err)
		}
		return nil, fmt.Errorf("sqlc could not compile the base queries:\n%s", strings.TrimSpace(out.String()))
	}
	for i, file := range files {
		if file == "" {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("reading sqlc output: %w", err)
		}
		var ef exportFile
		if err := json.Unmarshal(data, &ef); err != nil {
			return nil, fmt.Errorf("parsing sqlc output: %w", err)
		}
		places := queryPlaces(cfg.Dir, cfg.Blocks[i].Queries, root)
		qs := make([]Query, 0, len(ef.Queries))
		for _, q := range ef.Queries {
			item := Query{Name: q.Name, Cmd: q.Cmd, Text: q.Text, File: q.Filename}
			if p, ok := places[q.Name]; ok {
				item.File, item.Line = p.file, p.line
			}
			qs = append(qs, item)
		}
		result[i] = qs
	}
	return result, nil
}

type place struct {
	file string
	line int
}

var nameComment = regexp.MustCompile(`^\s*(?:--|/\*|#)\s*name:\s*(\S+)`)

// queryPlaces finds the "-- name: X" comment of every query under the given
// paths, so findings can point at a file and line.
func queryPlaces(dir string, paths []string, root string) map[string]place {
	places := map[string]place{}
	for _, p := range paths {
		for _, file := range sqlFiles(filepath.Join(dir, p)) {
			f, err := os.Open(file)
			if err != nil {
				continue
			}
			rel, err := filepath.Rel(root, file)
			if err != nil {
				rel = file
			}
			rel = filepath.ToSlash(rel)
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for n := 1; sc.Scan(); n++ {
				if m := nameComment.FindStringSubmatch(sc.Text()); m != nil {
					if _, seen := places[m[1]]; !seen {
						places[m[1]] = place{file: rel, line: n}
					}
				}
			}
			f.Close()
		}
	}
	return places
}

// sqlFiles returns path itself if it is a file, or the .sql files directly
// inside it if it is a directory, sorted by name.
func sqlFiles(path string) []string {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if !info.IsDir() {
		return []string{path}
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		if e.Type()&fs.ModeType == 0 && strings.HasSuffix(e.Name(), ".sql") {
			files = append(files, filepath.Join(path, e.Name()))
		}
	}
	sort.Strings(files)
	return files
}
