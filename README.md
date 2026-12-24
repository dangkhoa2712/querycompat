# querycompat

Check that the [sqlc](https://sqlc.dev) queries you have deployed today still work after the schema migrations of a pull request are applied.

During a deploy, migrations usually run first and the old code keeps serving for a while. `sqlc generate` and `sqlc vet` check the queries of the new code. querycompat checks the queries of the **old** code against the **new** schema, which is where a rolling deploy breaks.

```
$ querycompat check --base origin/main
error    db/queries/users.sql:1  GetUserEmail: fails on the new schema: column "email" does not exist
error    db/queries/users.sql:4  ListUsers: fails on the new schema: column "email" does not exist
error    db/queries/users.sql:7  GetUserAge: result column "age" changes type from text to integer
warning  db/queries/users.sql:10  GetUserName: result column "name" is no longer NOT NULL; deployed code that scans it into a non-null type fails on NULL
error    db/queries/users.sql:13  FindByAge: parameter $1 changes type from text to integer

Checked 7 queries from origin/main against the new schema: 4 errors, 1 warning.
```

It works offline against your own PostgreSQL server. No account, nothing is uploaded.

## What it reports

| Finding | Severity |
|---|---|
| A deployed query no longer prepares (dropped or renamed column, table, function, type) | error |
| A result column changes type | error |
| A parameter changes type | error |
| A query returns a different number of columns, or a column under another name | error |
| A result column loses its `NOT NULL` constraint | warning |

`sqlc vet` with the `sqlc/db-prepare` rule catches the first row when you point it at a migrated database yourself. It does not catch the others: a query that reads a column whose type changed still prepares.

## Requirements

- PostgreSQL. Other engines in your sqlc configuration are skipped.
- sqlc configuration version 2, and the `sqlc` binary on your `PATH`. Tested with sqlc v1.29.0 and v1.32.0.
- A PostgreSQL server where querycompat may create databases. It creates two scratch databases named `querycompat_…` per changed schema and drops them when it is done.
- Migrations as [goose](https://github.com/pressly/goose) SQL files, or a plain schema file.

## Install

```bash
go install github.com/dangkhoa2712/querycompat/cmd/querycompat@latest
```

## Use

From the directory that holds `sqlc.yaml`, on the branch with the new migrations:

```bash
export QUERYCOMPAT_DATABASE_URL='postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable'
querycompat check --base origin/main
```

| Flag | Meaning | Default |
|---|---|---|
| `--base` | Git revision holding the deployed code | `origin/main` |
| `--base-dir` | Directory holding the deployed code, instead of `--base` (git is then not needed) | |
| `--dir` | Project root of the new code | `.` |
| `--config` | sqlc configuration file, relative to `--dir` | `sqlc.yaml`, `sqlc.yml` or `sqlc.json` |
| `--database-url` | PostgreSQL server for scratch databases | `$QUERYCOMPAT_DATABASE_URL` |
| `--sqlc` | sqlc binary to run | `sqlc` |
| `--format` | `text` or `github` | `github` inside GitHub Actions, else `text` |
| `--fail-on` | Lowest severity that makes the command exit 1: `error` or `warning` | `error` |

Exit codes: `0` nothing found, `1` findings at or above `--fail-on`, `2` the check could not run.

When no schema file differs from the base, querycompat says so and exits `0` without touching the database.

### GitHub Actions

```yaml
jobs:
  querycompat:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:16
        env:
          POSTGRES_PASSWORD: postgres
        ports:
          - 5432:5432
        options: >-
          --health-cmd "pg_isready -U postgres"
          --health-interval 5s
          --health-retries 10
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v7
        with:
          go-version: stable
      - uses: sqlc-dev/setup-sqlc@v5
        with:
          sqlc-version: "1.32.0"
      - uses: dangkhoa2712/querycompat@v0.1.0
        with:
          database-url: postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable
```

Findings appear as annotations on the query files of the pull request. The action builds querycompat from source, so the job needs Go (`actions/setup-go`) and sqlc on its `PATH`.

`fetch-depth: 0` is needed so the base branch is available. On `pull_request` events GitHub checks out the merge of your branch into the base, so migrations that landed on the base after you branched are included.

## How it works

1. Reads the sqlc configuration, queries and schema of the base revision (`git archive`, nothing in your working tree is touched).
2. Asks `sqlc` for the compiled SQL of every base query, so sqlc macros such as `sqlc.arg` are already expanded.
3. Builds the base schema in one scratch database and the new schema in another. Directories of goose migrations are run by goose itself.
4. Prepares each base query on both databases, without running it, and compares parameter types, result columns and their `NOT NULL` constraints.

## What it does not catch

- **Constraints that only fail on execution.** A new `NOT NULL` column without a default breaks deployed `INSERT`s, and querycompat does not see it, because the statement still prepares.
- **Changes in meaning.** A column that keeps its name and type but holds something else.
- **Lock and downtime hazards** of the migration itself. Use [Squawk](https://github.com/sbdchd/squawk) for those.
- **Go migrations.** Only SQL migrations are run; querycompat prints a note when it skips Go ones.
- **Queries PostgreSQL cannot prepare on the base schema either.** They are listed as not checked.

A branch that is behind its base can produce false errors: base queries may use a column that a base migration added and your branch does not have yet. Rebase, or run the check on the merge as GitHub Actions does.

Migrations written for dbmate, sql-migrate, tern and golang-migrate are executed in file-name order on a best-effort basis. That path is not covered by tests yet.

## Safety

querycompat executes the migrations of the checked-out code on the server you give it. Point it at a throwaway PostgreSQL instance, never at production, and treat pull requests from people you do not trust as you would any other code that runs in CI.

## Development

```bash
QUERYCOMPAT_TEST_DATABASE_URL='postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable' go test ./...
```

Tests that need PostgreSQL or sqlc are skipped when they are missing.

## License

[Apache-2.0](LICENSE)
