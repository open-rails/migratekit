package buncheck

import (
	"context"
	"errors"
	"fmt"

	"github.com/uptrace/bun"
)

// PostgresInspector queries PostgreSQL system catalogs via bun.IDB to load
// table existence, columns, and primary key metadata.
type PostgresInspector struct {
	DB                bun.IDB
	IncludePrimaryKey bool
}

// InspectTable queries information_schema (and pg_catalog.pg_index when
// IncludePrimaryKey is true) for the specified schema and table.
func (p *PostgresInspector) InspectTable(ctx context.Context, schema, table string) (TableSchema, error) {
	if p == nil || p.DB == nil {
		return TableSchema{}, errors.New("buncheck: postgres inspector db is nil")
	}

	ts := TableSchema{
		Schema: schema,
		Table:  table,
	}

	var tableExists bool
	const existsQuery = `
		SELECT EXISTS (
			SELECT 1
			FROM information_schema.tables
			WHERE table_name = ? AND table_schema = ?
		)
	`
	if err := p.DB.NewRaw(existsQuery, table, schema).Scan(ctx, &tableExists); err != nil {
		return ts, fmt.Errorf("failed to check if table %s.%s exists: %w", schema, table, err)
	}
	if !tableExists {
		ts.Exists = false
		return ts, nil
	}
	ts.Exists = true

	var columns []ColumnInfo
	const columnsQuery = `
		SELECT column_name, data_type, udt_name, is_nullable
		FROM information_schema.columns
		WHERE table_name = ? AND table_schema = ?
		ORDER BY ordinal_position
	`
	if err := p.DB.NewRaw(columnsQuery, table, schema).Scan(ctx, &columns); err != nil {
		return ts, fmt.Errorf("failed to query columns for %s.%s: %w", schema, table, err)
	}
	ts.Columns = columns

	if p.IncludePrimaryKey {
		var pkCols []string
		const pkQuery = `
			SELECT a.attname AS column_name
			FROM pg_catalog.pg_index i
			JOIN pg_catalog.pg_class c ON c.oid = i.indrelid
			JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
			JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid AND a.attnum = ANY(i.indkey)
			WHERE i.indisprimary
			  AND n.nspname = ?
			  AND c.relname = ?
			ORDER BY array_position(i.indkey, a.attnum)
		`
		if err := p.DB.NewRaw(pkQuery, schema, table).Scan(ctx, &pkCols); err != nil {
			return ts, fmt.Errorf("failed to query primary key for %s.%s: %w", schema, table, err)
		}
		ts.PrimaryKey = pkCols
		pkSet := make(map[string]struct{}, len(pkCols))
		for _, col := range pkCols {
			pkSet[col] = struct{}{}
		}
		for i := range ts.Columns {
			if _, ok := pkSet[ts.Columns[i].ColumnName]; ok {
				ts.Columns[i].IsPrimaryKey = true
			}
		}
	}

	return ts, nil
}
