package check

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Column is one result column of a prepared query.
type Column struct {
	Name string
	Type string
	// FromTable is true when the column comes straight from a table column,
	// in which case NotNull is that column's NOT NULL constraint.
	FromTable bool
	NotNull   bool
}

// Shape is what a client must agree with the database on to run a query: the
// types of its parameters and of its result columns.
type Shape struct {
	Params  []string
	Columns []Column
}

// describer prepares queries on one database and names the types involved.
type describer struct {
	conn  *pgx.Conn
	types map[uint32]string
}

func newDescriber(ctx context.Context, connCfg *pgx.ConnConfig) (*describer, error) {
	conn, err := pgx.ConnectConfig(ctx, connCfg)
	if err != nil {
		return nil, err
	}
	return &describer{conn: conn, types: map[uint32]string{}}, nil
}

func (d *describer) close(ctx context.Context) { d.conn.Close(context.WithoutCancel(ctx)) }

// describe prepares sql without running it. A query the database rejects comes
// back as a *pgconn.PgError.
func (d *describer) describe(ctx context.Context, sql string) (*Shape, error) {
	sd, err := d.conn.PgConn().Prepare(ctx, "", sql, nil)
	if err != nil {
		return nil, err
	}
	shape := &Shape{}
	for _, oid := range sd.ParamOIDs {
		name, err := d.typeName(ctx, oid)
		if err != nil {
			return nil, err
		}
		shape.Params = append(shape.Params, name)
	}
	for _, f := range sd.Fields {
		name, err := d.typeName(ctx, f.DataTypeOID)
		if err != nil {
			return nil, err
		}
		col := Column{Name: f.Name, Type: name}
		if f.TableOID != 0 && f.TableAttributeNumber > 0 {
			err := d.conn.QueryRow(ctx,
				"SELECT attnotnull FROM pg_catalog.pg_attribute WHERE attrelid = $1 AND attnum = $2",
				f.TableOID, int16(f.TableAttributeNumber)).Scan(&col.NotNull)
			switch {
			case err == nil:
				col.FromTable = true
			case !errors.Is(err, pgx.ErrNoRows):
				return nil, err
			}
		}
		shape.Columns = append(shape.Columns, col)
	}
	return shape, nil
}

// typeName turns a type OID into a name that means the same thing in two
// databases. OIDs of enums and other user types differ between databases.
func (d *describer) typeName(ctx context.Context, oid uint32) (string, error) {
	if name, ok := d.types[oid]; ok {
		return name, nil
	}
	var name string
	if err := d.conn.QueryRow(ctx, "SELECT pg_catalog.format_type($1, NULL)", oid).Scan(&name); err != nil {
		return "", err
	}
	d.types[oid] = name
	return name, nil
}

// rejected reports whether err is the database refusing the query, as opposed
// to a connection or tool failure.
func rejected(err error) (*pgconn.PgError, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr, true
	}
	return nil, false
}
