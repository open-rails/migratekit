// Package buncheck compares uptrace/bun model definitions against live
// PostgreSQL table metadata to detect schema drift.
package buncheck

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/uptrace/bun"
)

// DefaultSchemaName is used when Config.DefaultSchema is empty and a model
// does not specify a schema prefix in its table tag.
const DefaultSchemaName = "public"

// Config controls how Check inspects and compares Bun models against PostgreSQL.
type Config struct {
	// DefaultSchema is used when a model's table tag omits a schema prefix
	// (e.g. "table:users" instead of "table:app.users"). Defaults to "public".
	DefaultSchema string

	// AllowedSchemas restricts checking to models whose resolved schema matches
	// an entry (case-insensitive). Empty checks models in all schemas.
	AllowedSchemas []string

	// ExcludeModels skips models whose struct name matches an entry
	// (case-insensitive).
	ExcludeModels []string

	// ExcludeTables skips models whose resolved table matches an entry
	// (case-insensitive). Entries may be "table" or "schema.table".
	ExcludeTables []string

	// AllowColumns allowlists specific columns from all column-level drift
	// checks (missing in model, missing in DB, scanonly collisions, type,
	// nullability, and primary key drift). Matching is case-insensitive and
	// accepts any of:
	//   - "schema.table.column"
	//   - "table.column"
	//   - "ModelName.column"
	//   - "column"
	AllowColumns []string

	// CheckPrimaryKeys enables primary key drift detection comparing
	// bun:",pk" fields against PostgreSQL PRIMARY KEY constraints.
	CheckPrimaryKeys bool

	// CheckNullability enables nullability drift detection comparing explicit
	// Bun nullability contracts against PostgreSQL is_nullable metadata.
	CheckNullability bool

	// CheckTypes enables SQL type drift detection comparing normalized Bun
	// column types against PostgreSQL column types.
	CheckTypes bool

	// OnSkip, if non-nil, is invoked when a model is skipped by ExcludeModels,
	// ExcludeTables, or AllowedSchemas.
	OnSkip func(modelName, reason string)

	// OnModel, if non-nil, is invoked after each checked model is evaluated.
	OnModel func(ModelResult)
}

func (c Config) defaultSchema() string {
	s := strings.TrimSpace(c.DefaultSchema)
	if s == "" {
		return DefaultSchemaName
	}
	return s
}

// ColumnInfo describes a PostgreSQL table column.
type ColumnInfo struct {
	ColumnName   string `bun:"column_name"`
	DataType     string `bun:"data_type"`
	UDTName      string `bun:"udt_name"`
	IsNullable   string `bun:"is_nullable"`
	IsPrimaryKey bool   `bun:"-"`
}

// Nullable reports whether the database column allows NULL values.
func (c ColumnInfo) Nullable() bool {
	return strings.EqualFold(strings.TrimSpace(c.IsNullable), "YES")
}

// EffectiveType returns the most specific PostgreSQL type string available for
// the column. For generic information_schema.data_type values ("ARRAY",
// "USER-DEFINED"), it prefers UDTName when populated.
func (c ColumnInfo) EffectiveType() string {
	dt := strings.TrimSpace(c.DataType)
	udt := strings.TrimSpace(c.UDTName)
	if udt != "" {
		upper := strings.ToUpper(dt)
		if dt == "" || upper == "ARRAY" || upper == "USER-DEFINED" {
			return udt
		}
	}
	return dt
}

// TableSchema describes the database schema for a single table.
type TableSchema struct {
	Schema     string
	Table      string
	Exists     bool
	Columns    []ColumnInfo
	PrimaryKey []string
}

// SchemaInspector retrieves table metadata from a database.
type SchemaInspector interface {
	InspectTable(ctx context.Context, schema, table string) (TableSchema, error)
}

// ModelFieldInfo describes a mapped struct field extracted from a Bun model.
type ModelFieldInfo struct {
	FieldName     string
	ColumnName    string
	BunTag        string
	GoType        string
	GoKind        string
	SQLType       string // explicit bun:"type:..." value, if any
	InferredType  string // normalized SQL type inferred from Go type, if known
	IsPK          bool
	NotNull       bool
	NullZero      bool
	AutoIncrement bool
	SoftDelete    bool
	ScanOnly      bool
	IsArray       bool
	IsPointer     bool
	IsNullType    bool
}

// ModelSpec is the reflection-derived schema specification of a Bun model.
type ModelSpec struct {
	ModelName      string
	Schema         string
	Table          string
	FullTable      string
	Fields         []ModelFieldInfo
	ScanOnlyFields []ModelFieldInfo
}

// ScanOnlyCollision records a bun:",scanonly" field that unexpectedly has a
// matching physical column in the database.
type ScanOnlyCollision struct {
	Column     ColumnInfo
	ModelField ModelFieldInfo
}

// TypeMismatch records a SQL type mismatch between a model field and DB column.
type TypeMismatch struct {
	ColumnName string
	FieldName  string
	GoType     string
	ModelType  string
	DBType     string
	RawDBType  string
}

// NullabilityMismatch records a nullability contract mismatch between a model
// field and a database column.
type NullabilityMismatch struct {
	ColumnName    string
	FieldName     string
	ModelNullable bool
	DBNullable    bool
	Reason        string
}

// PrimaryKeyDrift records a mismatch between bun:",pk" fields and the database
// PRIMARY KEY columns.
type PrimaryKeyDrift struct {
	ModelPK []string
	DBPK    []string
}

// ModelResult holds all drift findings for a single Bun model.
type ModelResult struct {
	ModelName             string
	Schema                string
	Table                 string
	TableName             string
	MissingInModel        []ColumnInfo
	MissingInDB           []ModelFieldInfo
	ScanOnlyCollisions    []ScanOnlyCollision
	TypeMismatches        []TypeMismatch
	NullabilityMismatches []NullabilityMismatch
	PrimaryKeyDrift       *PrimaryKeyDrift
	TableMissing          bool
	Error                 string
}

// HasIssues reports whether this model has any schema drift or inspection error.
func (r ModelResult) HasIssues() bool {
	return r.TableMissing ||
		r.Error != "" ||
		len(r.MissingInModel) > 0 ||
		len(r.MissingInDB) > 0 ||
		len(r.ScanOnlyCollisions) > 0 ||
		len(r.TypeMismatches) > 0 ||
		len(r.NullabilityMismatches) > 0 ||
		r.PrimaryKeyDrift != nil
}

// SkippedModel records a model that was skipped due to configuration filters.
type SkippedModel struct {
	ModelName string
	Reason    string
}

// Report aggregates comparison results across all models passed to Check.
type Report struct {
	Results []ModelResult
	Skipped []SkippedModel
}

// IssueCount returns the number of checked models with one or more issues.
func (r *Report) IssueCount() int {
	if r == nil {
		return 0
	}
	n := 0
	for _, res := range r.Results {
		if res.HasIssues() {
			n++
		}
	}
	return n
}

// CleanCount returns the number of checked models without issues.
func (r *Report) CleanCount() int {
	if r == nil {
		return 0
	}
	return len(r.Results) - r.IssueCount()
}

// HasIssues reports whether any checked model had schema drift or an error.
func (r *Report) HasIssues() bool {
	return r.IssueCount() > 0
}

// Err returns nil when all checked models match the database schema, or an
// error summarizing the number of models with inconsistencies.
func (r *Report) Err() error {
	issues := r.IssueCount()
	if issues == 0 {
		return nil
	}
	return fmt.Errorf("found schema inconsistencies in %d of %d models", issues, len(r.Results))
}

// Check compares each Bun model in models against PostgreSQL metadata via db.
//
// Per-model drift findings (missing tables, column mismatches, scanonly
// collisions, and optional PK/nullability/type drift) are collected in Report
// so every model is evaluated in one pass. Call report.Err() after printing
// report.WriteSummary(...) to fail on drift.
func Check(ctx context.Context, db bun.IDB, models []any, cfg Config) (*Report, error) {
	if db == nil {
		return nil, errors.New("buncheck: db is nil")
	}
	inspector := &PostgresInspector{
		DB:                db,
		IncludePrimaryKey: cfg.CheckPrimaryKeys,
	}
	return CheckWithInspector(ctx, inspector, models, cfg)
}

// CheckWithInspector runs schema drift checks using a custom SchemaInspector.
// This enables pure-Go testing and custom metadata sources without a live DB.
func CheckWithInspector(ctx context.Context, inspector SchemaInspector, models []any, cfg Config) (*Report, error) {
	if inspector == nil {
		return nil, errors.New("buncheck: inspector is nil")
	}

	filters := newFilterSet(cfg)
	defaultSchema := cfg.defaultSchema()
	report := &Report{}

	for _, model := range models {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		spec, err := InspectModel(model, defaultSchema)
		if err != nil {
			res := ModelResult{
				ModelName: modelNameFallback(model),
				Error:     err.Error(),
			}
			report.Results = append(report.Results, res)
			if cfg.OnModel != nil {
				cfg.OnModel(res)
			}
			continue
		}

		if reason, skip := filters.shouldSkipModel(spec); skip {
			report.Skipped = append(report.Skipped, SkippedModel{
				ModelName: spec.ModelName,
				Reason:    reason,
			})
			if cfg.OnSkip != nil {
				cfg.OnSkip(spec.ModelName, reason)
			}
			continue
		}

		tableSchema, err := inspector.InspectTable(ctx, spec.Schema, spec.Table)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			res := ModelResult{
				ModelName: spec.ModelName,
				Schema:    spec.Schema,
				Table:     spec.Table,
				TableName: spec.FullTable,
				Error:     err.Error(),
			}
			if strings.Contains(strings.ToLower(err.Error()), "does not exist") {
				res.TableMissing = true
			}
			report.Results = append(report.Results, res)
			if cfg.OnModel != nil {
				cfg.OnModel(res)
			}
			continue
		}

		res := compareModelWithFilters(spec, tableSchema, cfg, filters)
		report.Results = append(report.Results, res)
		if cfg.OnModel != nil {
			cfg.OnModel(res)
		}
	}

	return report, nil
}

// CompareModel compares an inspected ModelSpec against a TableSchema in pure Go.
func CompareModel(spec ModelSpec, table TableSchema, cfg Config) ModelResult {
	return compareModelWithFilters(spec, table, cfg, newFilterSet(cfg))
}

func compareModelWithFilters(spec ModelSpec, table TableSchema, cfg Config, filters filterSet) ModelResult {
	result := ModelResult{
		ModelName: spec.ModelName,
		Schema:    spec.Schema,
		Table:     spec.Table,
		TableName: spec.FullTable,
	}

	if !table.Exists {
		result.TableMissing = true
		return result
	}

	dbByName := make(map[string]ColumnInfo, len(table.Columns))
	for _, col := range table.Columns {
		dbByName[col.ColumnName] = col
	}

	fieldByName := make(map[string]ModelFieldInfo, len(spec.Fields))
	for _, f := range spec.Fields {
		fieldByName[f.ColumnName] = f
	}

	scanOnlyByName := make(map[string]ModelFieldInfo, len(spec.ScanOnlyFields))
	for _, f := range spec.ScanOnlyFields {
		scanOnlyByName[f.ColumnName] = f
		if filters.isColumnAllowed(spec, f.ColumnName) {
			continue
		}
		if col, exists := dbByName[f.ColumnName]; exists {
			result.ScanOnlyCollisions = append(result.ScanOnlyCollisions, ScanOnlyCollision{
				Column:     col,
				ModelField: f,
			})
		}
	}

	for _, col := range table.Columns {
		if filters.isColumnAllowed(spec, col.ColumnName) {
			continue
		}
		if _, inModel := fieldByName[col.ColumnName]; !inModel {
			if _, inScanOnly := scanOnlyByName[col.ColumnName]; !inScanOnly {
				result.MissingInModel = append(result.MissingInModel, col)
			}
		}
	}

	for _, f := range spec.Fields {
		if filters.isColumnAllowed(spec, f.ColumnName) {
			continue
		}
		col, exists := dbByName[f.ColumnName]
		if !exists {
			result.MissingInDB = append(result.MissingInDB, f)
			continue
		}

		if cfg.CheckTypes {
			if mismatch, ok := checkColumnType(f, col); ok {
				result.TypeMismatches = append(result.TypeMismatches, mismatch)
			}
		}

		if cfg.CheckNullability {
			if mismatch, ok := checkColumnNullability(f, col); ok {
				result.NullabilityMismatches = append(result.NullabilityMismatches, mismatch)
			}
		}
	}

	if cfg.CheckPrimaryKeys {
		result.PrimaryKeyDrift = checkPrimaryKeyDrift(spec, table, filters)
	}

	return result
}

func checkColumnNullability(f ModelFieldInfo, col ColumnInfo) (NullabilityMismatch, bool) {
	dbNullable := col.Nullable()

	// Explicit NOT NULL contracts take precedence (e.g. pk+nullzero is NOT NULL).
	if f.IsPK || f.NotNull || f.AutoIncrement {
		if dbNullable {
			reason := "bun tag requires NOT NULL"
			switch {
			case f.IsPK:
				reason = "primary key requires NOT NULL"
			case f.AutoIncrement:
				reason = "autoincrement requires NOT NULL"
			}
			return NullabilityMismatch{
				ColumnName:    f.ColumnName,
				FieldName:     f.FieldName,
				ModelNullable: false,
				DBNullable:    true,
				Reason:        reason,
			}, true
		}
		return NullabilityMismatch{}, false
	}

	// Explicit nullable contracts.
	if f.SoftDelete || f.IsPointer || f.IsNullType || f.NullZero {
		if !dbNullable {
			reason := "model field allows NULL"
			switch {
			case f.SoftDelete:
				reason = "soft_delete requires nullable column"
			case f.IsPointer:
				reason = "pointer field allows NULL"
			case f.IsNullType:
				reason = "sql.Null* field allows NULL"
			case f.NullZero:
				reason = "nullzero tag writes NULL for zero values"
			}
			return NullabilityMismatch{
				ColumnName:    f.ColumnName,
				FieldName:     f.FieldName,
				ModelNullable: true,
				DBNullable:    false,
				Reason:        reason,
			}, true
		}
		return NullabilityMismatch{}, false
	}

	return NullabilityMismatch{}, false
}

func checkPrimaryKeyDrift(spec ModelSpec, table TableSchema, filters filterSet) *PrimaryKeyDrift {
	var modelPK []string
	for _, f := range spec.Fields {
		if f.IsPK && !filters.isColumnAllowed(spec, f.ColumnName) {
			modelPK = append(modelPK, f.ColumnName)
		}
	}

	var dbPK []string
	if len(table.PrimaryKey) > 0 {
		for _, col := range table.PrimaryKey {
			if !filters.isColumnAllowed(spec, col) {
				dbPK = append(dbPK, col)
			}
		}
	} else {
		for _, col := range table.Columns {
			if col.IsPrimaryKey && !filters.isColumnAllowed(spec, col.ColumnName) {
				dbPK = append(dbPK, col.ColumnName)
			}
		}
	}

	modelSorted := uniqueSorted(modelPK)
	dbSorted := uniqueSorted(dbPK)
	if slices.Equal(modelSorted, dbSorted) {
		return nil
	}
	return &PrimaryKeyDrift{
		ModelPK: modelSorted,
		DBPK:    dbSorted,
	}
}

func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

type filterSet struct {
	allowedSchemas map[string]struct{}
	excludeModels  map[string]struct{}
	excludeTables  map[string]struct{}
	allowColumns   map[string]struct{}
}

func newFilterSet(cfg Config) filterSet {
	return filterSet{
		allowedSchemas: toLowerSet(cfg.AllowedSchemas),
		excludeModels:  toLowerSet(cfg.ExcludeModels),
		excludeTables:  toLowerSet(cfg.ExcludeTables),
		allowColumns:   toLowerSet(cfg.AllowColumns),
	}
}

func toLowerSet(items []string) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}
	m := make(map[string]struct{}, len(items))
	for _, item := range items {
		norm := strings.ToLower(strings.TrimSpace(item))
		if norm != "" {
			m[norm] = struct{}{}
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func (f filterSet) shouldSkipModel(spec ModelSpec) (string, bool) {
	if _, ok := f.excludeModels[strings.ToLower(spec.ModelName)]; ok {
		return "excluded model", true
	}
	if _, ok := f.excludeTables[strings.ToLower(spec.Table)]; ok {
		return "excluded table", true
	}
	if _, ok := f.excludeTables[strings.ToLower(spec.FullTable)]; ok {
		return "excluded table", true
	}
	if len(f.allowedSchemas) > 0 {
		if _, ok := f.allowedSchemas[strings.ToLower(spec.Schema)]; !ok {
			return fmt.Sprintf("schema %q not in allowed schemas", spec.Schema), true
		}
	}
	return "", false
}

func (f filterSet) isColumnAllowed(spec ModelSpec, columnName string) bool {
	if len(f.allowColumns) == 0 {
		return false
	}
	col := strings.ToLower(columnName)
	if _, ok := f.allowColumns[col]; ok {
		return true
	}
	if _, ok := f.allowColumns[strings.ToLower(spec.Table)+"."+col]; ok {
		return true
	}
	if _, ok := f.allowColumns[strings.ToLower(spec.FullTable)+"."+col]; ok {
		return true
	}
	if _, ok := f.allowColumns[strings.ToLower(spec.ModelName)+"."+col]; ok {
		return true
	}
	return false
}
