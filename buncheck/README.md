# buncheck

`github.com/open-rails/migratekit/buncheck` is a standalone Go submodule of `migratekit` that checks `uptrace/bun` model definitions against live PostgreSQL schemas for drift.

It lives in its own Go module (`buncheck/go.mod`) so consumers of the core `github.com/open-rails/migratekit` module never pull `github.com/uptrace/bun`.

## Usage

```go
report, err := buncheck.Check(ctx, db, models.ModelRegistry, buncheck.Config{
	DefaultSchema:    "app",
	ExcludeModels:    excludeModels,
	CheckPrimaryKeys: true,
	CheckNullability: true,
	CheckTypes:       true,
})
if err != nil {
	return err
}
_ = report.WriteSummary(out)
return report.Err()
```

## Capabilities

- **Column drift:** reports missing tables, model fields missing in the database, database columns missing in the model, and `bun:",scanonly"` fields that collide with physical columns.
- **Optional deeper checks:** enable `CheckPrimaryKeys`, `CheckNullability`, and/or `CheckTypes` on `Config`.
- **Filtering & allowlists:** `DefaultSchema`, `AllowedSchemas`, `ExcludeModels`, `ExcludeTables`, and `AllowColumns` (`column`, `table.column`, `schema.table.column`, `ModelName.column`).
- **Pure-Go unit testing:** `InspectModel`, `CompareModel`, and `CheckWithInspector` allow testing model definitions and diff logic without a live database.
