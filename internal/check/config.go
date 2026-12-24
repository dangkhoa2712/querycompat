package check

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// configNames are the file names sqlc looks for, in its order of preference.
var configNames = []string{"sqlc.yaml", "sqlc.yml", "sqlc.json"}

// Block is one entry of the "sql" list in a sqlc configuration.
type Block struct {
	Engine  string
	Schema  []string
	Queries []string
}

// Config is the part of a sqlc configuration that querycompat reads.
type Config struct {
	// Dir is the directory holding the configuration file. Schema and query
	// paths are relative to it.
	Dir    string
	Blocks []Block
}

// stringList accepts both "schema: dir" and "schema: [a, b]".
type stringList []string

func (s *stringList) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*s = []string{n.Value}
		return nil
	case yaml.SequenceNode:
		var out []string
		if err := n.Decode(&out); err != nil {
			return err
		}
		*s = out
		return nil
	}
	return fmt.Errorf("line %d: expected a path or a list of paths", n.Line)
}

type rawConfig struct {
	Version yaml.Node `yaml:"version"`
	SQL     []struct {
		Engine  string     `yaml:"engine"`
		Schema  stringList `yaml:"schema"`
		Queries stringList `yaml:"queries"`
	} `yaml:"sql"`
	Packages yaml.Node `yaml:"packages"`
}

// FindConfig returns the name of the sqlc configuration file in dir.
func FindConfig(dir string) (string, error) {
	for _, name := range configNames {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return name, nil
		}
	}
	return "", fmt.Errorf("no sqlc.yaml, sqlc.yml or sqlc.json in %s", dir)
}

// LoadConfig reads a version 2 sqlc configuration.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw rawConfig
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if raw.Version.Value != "2" {
		if raw.Version.Value == "1" || raw.Packages.Kind != 0 {
			return nil, fmt.Errorf("%s: sqlc configuration version 1 is not supported; querycompat needs version 2", path)
		}
		return nil, fmt.Errorf("%s: unsupported sqlc configuration version %q; querycompat needs version 2", path, raw.Version.Value)
	}
	cfg := &Config{Dir: filepath.Dir(path)}
	for _, b := range raw.SQL {
		cfg.Blocks = append(cfg.Blocks, Block{Engine: b.Engine, Schema: b.Schema, Queries: b.Queries})
	}
	if len(cfg.Blocks) == 0 {
		return nil, fmt.Errorf("%s: no \"sql\" entries", path)
	}
	return cfg, nil
}

// Scratch files that sit next to the base configuration while sqlc compiles
// the base queries. compileQueries removes them when it is done.
const (
	exportDirName    = ".querycompat-export"
	exportConfigName = ".querycompat-sqlc.yaml"
)

// writeExportConfig writes a sqlc configuration that compiles the PostgreSQL
// blocks of cfg to JSON and nothing else. It returns the file name and, for
// every block of cfg, the path of its JSON file ("" for skipped blocks).
func writeExportConfig(cfg *Config) (string, []string, error) {
	type jsonGen struct {
		Out      string `yaml:"out"`
		Filename string `yaml:"filename"`
	}
	type outBlock struct {
		Engine  string   `yaml:"engine"`
		Schema  []string `yaml:"schema"`
		Queries []string `yaml:"queries"`
		Gen     struct {
			JSON jsonGen `yaml:"json"`
		} `yaml:"gen"`
	}
	out := struct {
		Version string     `yaml:"version"`
		SQL     []outBlock `yaml:"sql"`
	}{Version: "2"}

	files := make([]string, len(cfg.Blocks))
	for i, b := range cfg.Blocks {
		if !isPostgres(b.Engine) {
			continue
		}
		rel := filepath.Join(exportDirName, fmt.Sprintf("%d", i))
		ob := outBlock{Engine: b.Engine, Schema: b.Schema, Queries: b.Queries}
		ob.Gen.JSON = jsonGen{Out: filepath.ToSlash(rel), Filename: "request.json"}
		out.SQL = append(out.SQL, ob)
		files[i] = filepath.Join(cfg.Dir, rel, "request.json")
	}
	if len(out.SQL) == 0 {
		return "", files, nil
	}
	data, err := yaml.Marshal(out)
	if err != nil {
		return "", nil, err
	}
	name := filepath.Join(cfg.Dir, exportConfigName)
	if err := os.WriteFile(name, data, 0o600); err != nil {
		return "", nil, err
	}
	return name, files, nil
}

func isPostgres(engine string) bool {
	return engine == "postgresql" || engine == "postgres"
}
