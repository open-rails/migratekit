package buncheck_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"testing"

	"github.com/open-rails/migratekit/buncheck"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/uptrace/bun/dialect/feature"
	"github.com/uptrace/bun/schema"
)

// stubDialect is a minimal Bun dialect for testing PostgresInspector against a
// fake database/sql driver without pulling in pgdialect or Docker.
type stubDialect struct {
	schema.BaseDialect
	tables *schema.Tables
}

func newStubDialect() *stubDialect {
	d := &stubDialect{}
	d.tables = schema.NewTables(d)
	return d
}

func (d *stubDialect) Init(*sql.DB)                                                     {}
func (d *stubDialect) Name() dialect.Name                                               { return dialect.PG }
func (d *stubDialect) Features() feature.Feature                                        { return feature.Returning }
func (d *stubDialect) Tables() *schema.Tables                                           { return d.tables }
func (d *stubDialect) OnTable(*schema.Table)                                            {}
func (d *stubDialect) IdentQuote() byte                                                 { return '"' }
func (d *stubDialect) DefaultVarcharLen() int                                           { return 0 }
func (d *stubDialect) DefaultSchema() string                                            { return "public" }
func (d *stubDialect) AppendSequence(b []byte, _ *schema.Table, _ *schema.Field) []byte { return b }

type stubConnector struct {
	handler func(query string) ([]string, [][]driver.Value, error)
}

func (c *stubConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubConn{handler: c.handler}, nil
}
func (c *stubConnector) Driver() driver.Driver { return nil }

type stubConn struct {
	handler func(query string) ([]string, [][]driver.Value, error)
}

func (c *stubConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *stubConn) Close() error                        { return nil }
func (c *stubConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *stubConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	cols, rows, err := c.handler(query)
	if err != nil {
		return nil, err
	}
	return &stubRows{cols: cols, rows: rows}, nil
}

type stubRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *stubRows) Columns() []string { return r.cols }
func (r *stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func TestPostgresInspectorAndCheckEndToEnd(t *testing.T) {
	sqldb := sql.OpenDB(&stubConnector{
		handler: func(query string) ([]string, [][]driver.Value, error) {
			switch {
			case strings.Contains(query, "information_schema.tables"):
				exists := strings.Contains(query, "'events'")
				return []string{"exists"}, [][]driver.Value{{exists}}, nil
			case strings.Contains(query, "information_schema.columns"):
				return []string{"column_name", "data_type", "udt_name", "is_nullable"}, [][]driver.Value{
					{"id", "bigint", "int8", "NO"},
					{"title", "character varying", "varchar", "NO"},
				}, nil
			case strings.Contains(query, "pg_catalog.pg_index"):
				return []string{"column_name"}, [][]driver.Value{
					{"id"},
				}, nil
			default:
				return nil, nil, driver.ErrBadConn
			}
		},
	})
	defer sqldb.Close()

	db := bun.NewDB(sqldb, newStubDialect())
	defer db.Close()

	report, err := buncheck.Check(
		context.Background(),
		db,
		[]any{(*sampleAutoInc)(nil), (*sampleNoBaseModel)(nil)},
		buncheck.Config{
			DefaultSchema:    "app",
			CheckPrimaryKeys: true,
			CheckNullability: true,
			CheckTypes:       true,
		},
	)
	if err != nil {
		t.Fatalf("Check error: %v", err)
	}
	if len(report.Results) != 2 {
		t.Fatalf("len(Results) = %d, want 2", len(report.Results))
	}
	if report.Results[0].HasIssues() {
		t.Errorf("sampleAutoInc should be clean, got: %+v", report.Results[0])
	}
	if !report.Results[1].TableMissing {
		t.Errorf("sampleNoBaseModel should have TableMissing=true, got: %+v", report.Results[1])
	}
}
