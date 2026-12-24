// Command querycompat checks that the sqlc queries deployed today still work
// after the schema migrations of a change are applied.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/dangkhoa2712/querycompat/internal/check"
)

const usage = `querycompat checks that the sqlc queries deployed today still work after the
schema migrations of a change are applied.

Usage:
  querycompat check [flags]    compare the base queries with the new schema
  querycompat version          print the version

Run "querycompat check -h" for the flags.
`

// Exit codes.
const (
	exitOK       = 0
	exitFindings = 1
	exitFailure  = 2
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitFailure
	}
	switch args[0] {
	case "check":
		return runCheck(ctx, args[1:], stdout, stderr)
	case "version", "--version":
		fmt.Fprintln(stdout, version())
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	fmt.Fprintf(stderr, "querycompat: unknown command %q\n\n%s", args[0], usage)
	return exitFailure
}

func runCheck(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("querycompat check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		opts   check.Options
		format string
		failOn string
	)
	fs.StringVar(&opts.Dir, "dir", ".", "project root of the new code")
	fs.StringVar(&opts.Config, "config", "", "sqlc configuration file, relative to --dir (default: sqlc.yaml, sqlc.yml or sqlc.json)")
	fs.StringVar(&opts.Base, "base", "origin/main", "git revision holding the deployed code")
	fs.StringVar(&opts.BaseDir, "base-dir", "", "directory holding the deployed code, instead of --base")
	fs.StringVar(&opts.DatabaseURL, "database-url", os.Getenv("QUERYCOMPAT_DATABASE_URL"),
		"PostgreSQL server for scratch databases; its user must be allowed to create databases (default: $QUERYCOMPAT_DATABASE_URL)")
	fs.StringVar(&opts.Sqlc, "sqlc", "sqlc", "sqlc binary to run")
	fs.StringVar(&format, "format", "", "output format: text or github (default: github inside GitHub Actions, else text)")
	fs.StringVar(&failOn, "fail-on", "error", "lowest severity that makes the command exit 1: error or warning")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitFailure
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "querycompat: unexpected argument %q\n", fs.Arg(0))
		return exitFailure
	}
	if format == "" {
		format = "text"
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			format = "github"
		}
	}
	if format != "text" && format != "github" {
		fmt.Fprintf(stderr, "querycompat: --format must be text or github, not %q\n", format)
		return exitFailure
	}
	threshold := check.Error
	switch failOn {
	case "error":
	case "warning":
		threshold = check.Warning
	default:
		fmt.Fprintf(stderr, "querycompat: --fail-on must be error or warning, not %q\n", failOn)
		return exitFailure
	}

	res, err := check.Run(ctx, opts)
	if err != nil {
		fmt.Fprintf(stderr, "querycompat: %v\n", err)
		return exitFailure
	}
	base := opts.Base
	if opts.BaseDir != "" {
		base = opts.BaseDir
	}
	if format == "github" {
		check.WriteGitHub(stdout, res, base)
	} else {
		check.WriteText(stdout, res, base)
	}
	for _, f := range res.Findings {
		if f.Severity >= threshold {
			return exitFindings
		}
	}
	return exitOK
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
