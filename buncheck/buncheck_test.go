package buncheck_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/open-rails/migratekit/buncheck"
	"github.com/uptrace/bun"
)

type UUID [16]byte
type MD5Hash [16]byte
type NullUUID struct {
	UUID  UUID
	Valid bool
}
type customEventType string

type customValuer struct {
	Raw string
}

func (c customValuer) Value() (driver.Value, error) { return c.Raw, nil }

type auditTimestamps struct {
	CreatedAt time.Time `bun:",notnull,type:timestamptz,default:current_timestamp"`
	UpdatedAt time.Time `bun:",notnull,type:timestamptz,default:current_timestamp"`
}

type embedAddress struct {
	City string `bun:"city,notnull"`
	Zip  string `bun:"zip"`
}

type sampleUserSettings struct {
	bun.BaseModel `bun:"table:doujins.user_settings,alias:us"`

	UserID         UUID            `bun:",pk,type:uuid"`
	Theme          *string         `bun:"theme"`
	SlideshowSpeed *int            `bun:"slideshow_speed"`
	EmailUpdates   bool            `bun:"email_updates,notnull,default:true"`
	EventType      customEventType `bun:"event_type,notnull"`
	Payload        json.RawMessage `bun:"payload,type:jsonb,nullzero"`
	Tags           []string        `bun:"tags,array"`
	Meta           map[string]any  `bun:"meta,type:jsonb"`
	Custom         customValuer    `bun:"custom_col"`
	ComputedRank   int             `bun:"computed_rank,scanonly"`
	IgnoredField   string          `bun:"-"`
	unexported     string
	RelParent      *sampleUserSettings `bun:"rel:belongs-to,join:user_id=user_id"`
	RelMany        []sampleCompositePK `bun:"m2m:user_items,join:User=Item"`
	DeletedAt      time.Time           `bun:",soft_delete,type:timestamptz,nullzero"`
	auditTimestamps
}

type sampleCompositePK struct {
	bun.BaseModel `bun:"table:request_artists"`

	RequestID UUID           `bun:",pk,type:uuid"`
	Position  int            `bun:",pk"`
	Name      string         `bun:"column:pk,notnull"`
	Note      sql.NullString `bun:"note"`
	Billing   embedAddress   `bun:"embed:billing_"`
	Price     string         `bun:"price,type:numeric(10,2),notnull"`
}

type sampleAutoInc struct {
	bun.BaseModel `bun:"table:\"app\".\"events\""`

	ID    int64  `bun:",pk,autoincrement"`
	Title string `bun:"title,notnull"`
}

type sampleNoBaseModel struct {
	ID       int64  `bun:",pk"`
	UserID   int64  `bun:",notnull"`
	HTMLBody string `bun:"html_body"`
}

type fakeInspector struct {
	tables map[string]buncheck.TableSchema
	errs   map[string]error
	calls  []string
}

func (f *fakeInspector) InspectTable(_ context.Context, schema, table string) (buncheck.TableSchema, error) {
	key := schema + "." + table
	f.calls = append(f.calls, key)
	if err, ok := f.errs[key]; ok {
		return buncheck.TableSchema{Schema: schema, Table: table}, err
	}
	if ts, ok := f.tables[key]; ok {
		return ts, nil
	}
	return buncheck.TableSchema{Schema: schema, Table: table, Exists: false}, nil
}

func TestInspectModel(t *testing.T) {
	t.Run("typed nil pointer and rich tags", func(t *testing.T) {
		spec, err := buncheck.InspectModel((*sampleUserSettings)(nil), "public")
		if err != nil {
			t.Fatalf("InspectModel error: %v", err)
		}
		if spec.ModelName != "sampleUserSettings" {
			t.Errorf("ModelName = %q, want sampleUserSettings", spec.ModelName)
		}
		if spec.Schema != "doujins" || spec.Table != "user_settings" || spec.FullTable != "doujins.user_settings" {
			t.Errorf("table = (%q, %q, %q), want (doujins, user_settings, doujins.user_settings)",
				spec.Schema, spec.Table, spec.FullTable)
		}

		byCol := make(map[string]buncheck.ModelFieldInfo)
		for _, f := range spec.Fields {
			byCol[f.ColumnName] = f
		}

		expectedCols := []string{
			"user_id", "theme", "slideshow_speed", "email_updates",
			"event_type", "payload", "tags", "meta", "custom_col",
			"deleted_at", "created_at", "updated_at",
		}
		for _, col := range expectedCols {
			if _, ok := byCol[col]; !ok {
				t.Errorf("missing expected field for column %q", col)
			}
		}
		for _, excluded := range []string{"ignored_field", "unexported", "rel_parent", "rel_many", "computed_rank"} {
			if _, ok := byCol[excluded]; ok {
				t.Errorf("field %q should not be in regular Fields", excluded)
			}
		}

		if len(spec.ScanOnlyFields) != 1 || spec.ScanOnlyFields[0].ColumnName != "computed_rank" {
			t.Errorf("ScanOnlyFields = %+v, want [computed_rank]", spec.ScanOnlyFields)
		}
		if !byCol["user_id"].IsPK || !byCol["user_id"].NotNull || byCol["user_id"].SQLType != "uuid" {
			t.Errorf("unexpected user_id field: %+v", byCol["user_id"])
		}
		if !byCol["tags"].IsArray || byCol["tags"].InferredType != "text[]" {
			t.Errorf("unexpected tags field: %+v", byCol["tags"])
		}
		if byCol["custom_col"].InferredType != "" {
			t.Errorf("custom Valuer should have empty InferredType, got %q", byCol["custom_col"].InferredType)
		}
		if !byCol["deleted_at"].SoftDelete || !byCol["deleted_at"].NullZero {
			t.Errorf("unexpected deleted_at field: %+v", byCol["deleted_at"])
		}
	})

	t.Run("default schema, column option, embed prefix, numeric modifier", func(t *testing.T) {
		spec, err := buncheck.InspectModel(&sampleCompositePK{}, "hentai0")
		if err != nil {
			t.Fatalf("InspectModel error: %v", err)
		}
		if spec.Schema != "hentai0" || spec.Table != "request_artists" {
			t.Fatalf("got %s.%s, want hentai0.request_artists", spec.Schema, spec.Table)
		}

		byCol := make(map[string]buncheck.ModelFieldInfo)
		for _, f := range spec.Fields {
			byCol[f.ColumnName] = f
		}
		for _, col := range []string{"request_id", "position", "pk", "note", "billing_city", "billing_zip", "price"} {
			if _, ok := byCol[col]; !ok {
				t.Errorf("missing expected column %q", col)
			}
		}
		if byCol["price"].SQLType != "numeric(10,2)" {
			t.Errorf("price SQLType = %q, want numeric(10,2)", byCol["price"].SQLType)
		}
		if !byCol["note"].IsNullType {
			t.Errorf("note should be marked IsNullType")
		}
	})

	t.Run("quoted schema and table, autoincrement", func(t *testing.T) {
		spec, err := buncheck.InspectModel(sampleAutoInc{}, "")
		if err != nil {
			t.Fatalf("InspectModel error: %v", err)
		}
		if spec.Schema != "app" || spec.Table != "events" {
			t.Errorf("got %s.%s, want app.events", spec.Schema, spec.Table)
		}
		if !spec.Fields[0].AutoIncrement || !spec.Fields[0].NotNull || !spec.Fields[0].NullZero {
			t.Errorf("unexpected autoincrement field: %+v", spec.Fields[0])
		}
	})

	t.Run("fallback table name without BaseModel and acronyms", func(t *testing.T) {
		spec, err := buncheck.InspectModel(sampleNoBaseModel{}, "")
		if err != nil {
			t.Fatalf("InspectModel error: %v", err)
		}
		if spec.Schema != "public" || spec.Table != "sample_no_base_model" {
			t.Errorf("got %s.%s, want public.sample_no_base_model", spec.Schema, spec.Table)
		}
		if spec.Fields[0].ColumnName != "id" || spec.Fields[1].ColumnName != "user_id" {
			t.Errorf("unexpected column names: %+v", spec.Fields)
		}
	})

	t.Run("invalid models return errors", func(t *testing.T) {
		if _, err := buncheck.InspectModel(nil, "public"); err == nil {
			t.Error("expected error for nil model")
		}
		if _, err := buncheck.InspectModel("not-a-struct", "public"); err == nil {
			t.Error("expected error for string model")
		}
	})
}

func TestNormalizeSQLType(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"timestamp with time zone", "timestamptz"},
		{"timestamp(6) with time zone", "timestamptz"},
		{"TIMESTAMPTZ", "timestamptz"},
		{"timestamp without time zone", "timestamp"},
		{"character varying", "varchar"},
		{"character varying(255)", "varchar"},
		{"varchar(64)", "varchar"},
		{"bpchar", "char"},
		{"character(2)", "char"},
		{"int4", "integer"},
		{"INT", "integer"},
		{"serial", "integer"},
		{"int8", "bigint"},
		{"bigserial", "bigint"},
		{"int2", "smallint"},
		{"bool", "boolean"},
		{"float4", "real"},
		{"float8", "double precision"},
		{"decimal(10, 2)", "numeric"},
		{"numeric(18,4)", "numeric"},
		{"_text", "text[]"},
		{"_int8", "bigint[]"},
		{"_uuid", "uuid[]"},
		{"character varying[]", "varchar[]"},
		{"pg_catalog.int4", "integer"},
		{"text array", "text[]"},
		{"jsonb", "jsonb"},
		{"uuid", "uuid"},
		{"bytea", "bytea"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := buncheck.NormalizeSQLType(tc.in); got != tc.want {
			t.Errorf("NormalizeSQLType(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestInferSQLTypeAndCompatibility(t *testing.T) {
	if got := buncheck.InferSQLType(reflect.TypeOf(time.Time{})); got != "timestamptz" {
		t.Errorf("InferSQLType(time.Time) = %q", got)
	}
	if got := buncheck.InferSQLType(reflect.TypeOf(UUID{})); got != "uuid" {
		t.Errorf("InferSQLType(UUID) = %q", got)
	}
	if got := buncheck.InferSQLType(reflect.TypeOf(NullUUID{})); got != "uuid" {
		t.Errorf("InferSQLType(NullUUID) = %q", got)
	}
	if got := buncheck.InferSQLType(reflect.TypeOf(MD5Hash{})); got != "" {
		t.Errorf("InferSQLType(MD5Hash) = %q, want empty", got)
	}
	if got := buncheck.InferSQLType(reflect.TypeOf([]byte{})); got != "bytea" {
		t.Errorf("InferSQLType([]byte) = %q", got)
	}
	if got := buncheck.InferSQLType(reflect.TypeOf(json.RawMessage{})); got != "jsonb" {
		t.Errorf("InferSQLType(json.RawMessage) = %q", got)
	}
	if got := buncheck.InferSQLType(reflect.TypeOf(sql.NullInt32{})); got != "integer" {
		t.Errorf("InferSQLType(sql.NullInt32) = %q", got)
	}

	// Explicit type requires exact normalized equality.
	if !buncheck.TypesCompatible("timestamptz", "timestamp with time zone", true) {
		t.Error("explicit timestamptz should match timestamp with time zone")
	}
	if buncheck.TypesCompatible("timestamptz", "timestamp without time zone", true) {
		t.Error("explicit timestamptz should NOT match timestamp without time zone")
	}
	if buncheck.TypesCompatible("jsonb", "json", true) {
		t.Error("explicit jsonb should NOT match json")
	}

	// Inferred types allow idiomatic PostgreSQL equivalents.
	if !buncheck.TypesCompatible("text", "character varying", false) {
		t.Error("inferred text should match character varying")
	}
	if !buncheck.TypesCompatible("timestamptz", "timestamp without time zone", false) {
		t.Error("inferred timestamptz should match timestamp without time zone")
	}
	if !buncheck.TypesCompatible("jsonb", "json", false) {
		t.Error("inferred jsonb should match json")
	}
	if buncheck.TypesCompatible("bigint", "text", false) {
		t.Error("bigint must not match text")
	}
}

func TestCompareModelCleanAndDrift(t *testing.T) {
	spec, err := buncheck.InspectModel((*sampleUserSettings)(nil), "doujins")
	if err != nil {
		t.Fatalf("InspectModel: %v", err)
	}

	cleanTable := buncheck.TableSchema{
		Schema:     "doujins",
		Table:      "user_settings",
		Exists:     true,
		PrimaryKey: []string{"user_id"},
		Columns: []buncheck.ColumnInfo{
			{ColumnName: "user_id", DataType: "uuid", UDTName: "uuid", IsNullable: "NO"},
			{ColumnName: "theme", DataType: "character varying", UDTName: "varchar", IsNullable: "YES"},
			{ColumnName: "slideshow_speed", DataType: "integer", UDTName: "int4", IsNullable: "YES"},
			{ColumnName: "email_updates", DataType: "boolean", UDTName: "bool", IsNullable: "NO"},
			{ColumnName: "event_type", DataType: "USER-DEFINED", UDTName: "notification_event_type", IsNullable: "NO"},
			{ColumnName: "payload", DataType: "jsonb", UDTName: "jsonb", IsNullable: "YES"},
			{ColumnName: "tags", DataType: "ARRAY", UDTName: "_text", IsNullable: "YES"},
			{ColumnName: "meta", DataType: "jsonb", UDTName: "jsonb", IsNullable: "YES"},
			{ColumnName: "custom_col", DataType: "text", UDTName: "text", IsNullable: "NO"},
			{ColumnName: "deleted_at", DataType: "timestamp with time zone", UDTName: "timestamptz", IsNullable: "YES"},
			{ColumnName: "created_at", DataType: "timestamp with time zone", UDTName: "timestamptz", IsNullable: "NO"},
			{ColumnName: "updated_at", DataType: "timestamp with time zone", UDTName: "timestamptz", IsNullable: "NO"},
		},
	}

	strictCfg := buncheck.Config{
		DefaultSchema:    "doujins",
		CheckPrimaryKeys: true,
		CheckNullability: true,
		CheckTypes:       true,
	}

	res := buncheck.CompareModel(spec, cleanTable, strictCfg)
	if res.HasIssues() {
		t.Fatalf("expected clean comparison, got issues: %+v", res)
	}

	// Introduce every drift category simultaneously.
	driftedTable := buncheck.TableSchema{
		Schema:     "doujins",
		Table:      "user_settings",
		Exists:     true,
		PrimaryKey: []string{"user_id", "extra_pk"},
		Columns: []buncheck.ColumnInfo{
			// PK column is wrongly nullable
			{ColumnName: "user_id", DataType: "uuid", UDTName: "uuid", IsNullable: "YES"},
			// Pointer field is wrongly NOT NULL in DB
			{ColumnName: "theme", DataType: "text", UDTName: "text", IsNullable: "NO"},
			// Type mismatch: slideshow_speed is *int, DB has text
			{ColumnName: "slideshow_speed", DataType: "text", UDTName: "text", IsNullable: "YES"},
			// Missing in DB: email_updates omitted
			{ColumnName: "event_type", DataType: "USER-DEFINED", UDTName: "notification_event_type", IsNullable: "NO"},
			// Explicit type:jsonb vs DB json -> mismatch
			{ColumnName: "payload", DataType: "json", UDTName: "json", IsNullable: "YES"},
			// Explicit ,array []string vs DB _int4 -> mismatch
			{ColumnName: "tags", DataType: "ARRAY", UDTName: "_int4", IsNullable: "YES"},
			{ColumnName: "meta", DataType: "jsonb", UDTName: "jsonb", IsNullable: "YES"},
			{ColumnName: "custom_col", DataType: "text", UDTName: "text", IsNullable: "NO"},
			// soft_delete column is wrongly NOT NULL
			{ColumnName: "deleted_at", DataType: "timestamp with time zone", UDTName: "timestamptz", IsNullable: "NO"},
			{ColumnName: "created_at", DataType: "timestamp with time zone", UDTName: "timestamptz", IsNullable: "NO"},
			// Explicit type:timestamptz vs timestamp without time zone -> mismatch
			{ColumnName: "updated_at", DataType: "timestamp without time zone", UDTName: "timestamp", IsNullable: "NO"},
			// ScanOnly collision (must still be reported even when MissingInDB is non-empty!)
			{ColumnName: "computed_rank", DataType: "integer", UDTName: "int4", IsNullable: "YES"},
			// Extra column in DB missing in model
			{ColumnName: "legacy_blob", DataType: "bytea", UDTName: "bytea", IsNullable: "YES"},
		},
	}

	drifted := buncheck.CompareModel(spec, driftedTable, strictCfg)
	if !drifted.HasIssues() {
		t.Fatal("expected drifted result to have issues")
	}
	if len(drifted.MissingInDB) != 1 || drifted.MissingInDB[0].ColumnName != "email_updates" {
		t.Errorf("MissingInDB = %+v, want [email_updates]", drifted.MissingInDB)
	}
	if len(drifted.MissingInModel) != 1 || drifted.MissingInModel[0].ColumnName != "legacy_blob" {
		t.Errorf("MissingInModel = %+v, want [legacy_blob]", drifted.MissingInModel)
	}
	if len(drifted.ScanOnlyCollisions) != 1 || drifted.ScanOnlyCollisions[0].Column.ColumnName != "computed_rank" {
		t.Errorf("ScanOnlyCollisions = %+v, want [computed_rank]", drifted.ScanOnlyCollisions)
	}
	if len(drifted.TypeMismatches) != 4 {
		t.Errorf("TypeMismatches count = %d, want 4: %+v", len(drifted.TypeMismatches), drifted.TypeMismatches)
	}
	if len(drifted.NullabilityMismatches) != 3 {
		t.Errorf("NullabilityMismatches count = %d, want 3: %+v", len(drifted.NullabilityMismatches), drifted.NullabilityMismatches)
	}
	if drifted.PrimaryKeyDrift == nil {
		t.Fatal("expected PrimaryKeyDrift")
	}
	if strings.Join(drifted.PrimaryKeyDrift.ModelPK, ",") != "user_id" ||
		strings.Join(drifted.PrimaryKeyDrift.DBPK, ",") != "extra_pk,user_id" {
		t.Errorf("unexpected PrimaryKeyDrift: %+v", drifted.PrimaryKeyDrift)
	}
}

func TestPrimaryKeyDriftOrderInsensitive(t *testing.T) {
	spec, err := buncheck.InspectModel(&sampleCompositePK{}, "app")
	if err != nil {
		t.Fatalf("InspectModel: %v", err)
	}
	table := buncheck.TableSchema{
		Schema:     "app",
		Table:      "request_artists",
		Exists:     true,
		PrimaryKey: []string{"position", "request_id"}, // reverse order vs struct fields
		Columns: []buncheck.ColumnInfo{
			{ColumnName: "request_id", DataType: "uuid", IsNullable: "NO"},
			{ColumnName: "position", DataType: "integer", IsNullable: "NO"},
			{ColumnName: "pk", DataType: "text", IsNullable: "NO"},
			{ColumnName: "note", DataType: "text", IsNullable: "YES"},
			{ColumnName: "billing_city", DataType: "text", IsNullable: "NO"},
			{ColumnName: "billing_zip", DataType: "text", IsNullable: "YES"},
			{ColumnName: "price", DataType: "numeric", IsNullable: "NO"},
		},
	}

	res := buncheck.CompareModel(spec, table, buncheck.Config{
		CheckPrimaryKeys: true,
		CheckNullability: true,
		CheckTypes:       true,
	})
	if res.HasIssues() {
		t.Fatalf("expected clean composite PK match, got: %+v", res)
	}
}

func TestAllowlistsAndSchemaFilters(t *testing.T) {
	inspector := &fakeInspector{
		tables: map[string]buncheck.TableSchema{
			"doujins.user_settings": {
				Schema:     "doujins",
				Table:      "user_settings",
				Exists:     true,
				PrimaryKey: []string{"user_id"},
				Columns: []buncheck.ColumnInfo{
					{ColumnName: "user_id", DataType: "uuid", IsNullable: "NO"},
					{ColumnName: "theme", DataType: "text", IsNullable: "YES"},
					{ColumnName: "slideshow_speed", DataType: "integer", IsNullable: "YES"},
					{ColumnName: "email_updates", DataType: "boolean", IsNullable: "NO"},
					{ColumnName: "event_type", DataType: "text", IsNullable: "NO"},
					{ColumnName: "payload", DataType: "jsonb", IsNullable: "YES"},
					{ColumnName: "tags", DataType: "ARRAY", UDTName: "_text", IsNullable: "YES"},
					{ColumnName: "meta", DataType: "jsonb", IsNullable: "YES"},
					{ColumnName: "custom_col", DataType: "text", IsNullable: "NO"},
					{ColumnName: "deleted_at", DataType: "timestamp with time zone", IsNullable: "YES"},
					{ColumnName: "created_at", DataType: "timestamp with time zone", IsNullable: "NO"},
					{ColumnName: "updated_at", DataType: "timestamp with time zone", IsNullable: "NO"},
					// Extra columns that should be allowlisted by different patterns:
					{ColumnName: "global_search_vec", DataType: "tsvector", IsNullable: "YES"},
					{ColumnName: "table_only_extra", DataType: "text", IsNullable: "YES"},
					{ColumnName: "schema_table_extra", DataType: "text", IsNullable: "YES"},
					{ColumnName: "model_scoped_extra", DataType: "text", IsNullable: "YES"},
				},
			},
		},
	}

	var skipped []string
	var checked []string

	report, err := buncheck.CheckWithInspector(
		context.Background(),
		inspector,
		[]any{
			(*sampleUserSettings)(nil),
			(*sampleCompositePK)(nil), // excluded via ExcludeModels
			(*sampleAutoInc)(nil),     // filtered out via AllowedSchemas ("app" != "doujins")
			(*sampleNoBaseModel)(nil), // excluded via ExcludeTables
		},
		buncheck.Config{
			DefaultSchema:  "doujins",
			AllowedSchemas: []string{"DOUJINS"},
			ExcludeModels:  []string{"samplecompositepk"},
			ExcludeTables:  []string{"doujins.sample_no_base_model"},
			AllowColumns: []string{
				"global_search_vec",
				"user_settings.table_only_extra",
				"doujins.user_settings.schema_table_extra",
				"sampleUserSettings.model_scoped_extra",
			},
			CheckPrimaryKeys: true,
			CheckNullability: true,
			CheckTypes:       true,
			OnSkip: func(modelName, reason string) {
				skipped = append(skipped, modelName+":"+reason)
			},
			OnModel: func(res buncheck.ModelResult) {
				checked = append(checked, res.ModelName)
			},
		},
	)
	if err != nil {
		t.Fatalf("CheckWithInspector error: %v", err)
	}
	if report.HasIssues() {
		t.Fatalf("expected zero issues after allowlists, got:\n%s", report.String())
	}
	if report.Err() != nil {
		t.Errorf("expected nil report.Err(), got %v", report.Err())
	}
	if len(checked) != 1 || checked[0] != "sampleUserSettings" {
		t.Errorf("checked = %v, want [sampleUserSettings]", checked)
	}
	if len(skipped) != 3 {
		t.Errorf("skipped = %v, want 3 entries", skipped)
	}
	if len(report.Skipped) != 3 {
		t.Errorf("report.Skipped = %+v, want 3 entries", report.Skipped)
	}
}

func TestCheckWithInspectorErrorsAndFormatting(t *testing.T) {
	inspector := &fakeInspector{
		tables: map[string]buncheck.TableSchema{
			"app.events": {
				Schema:     "app",
				Table:      "events",
				Exists:     true,
				PrimaryKey: []string{"id"},
				Columns: []buncheck.ColumnInfo{
					{ColumnName: "id", DataType: "bigint", IsNullable: "NO"},
					{ColumnName: "title", DataType: "text", IsNullable: "NO"},
				},
			},
		},
		errs: map[string]error{
			"doujins.user_settings": errors.New("permission denied"),
		},
	}

	report, err := buncheck.CheckWithInspector(
		context.Background(),
		inspector,
		[]any{
			(*sampleAutoInc)(nil),      // clean
			(*sampleCompositePK)(nil),  // missing table
			(*sampleUserSettings)(nil), // query error
		},
		buncheck.Config{
			DefaultSchema:    "doujins",
			CheckPrimaryKeys: true,
			CheckNullability: true,
			CheckTypes:       true,
		},
	)
	if err != nil {
		t.Fatalf("unexpected fatal error: %v", err)
	}
	if report.IssueCount() != 2 || report.CleanCount() != 1 {
		t.Fatalf("counts = (issues=%d, clean=%d), want (2, 1)", report.IssueCount(), report.CleanCount())
	}
	if report.Err() == nil {
		t.Fatal("expected non-nil report.Err()")
	}

	var out bytes.Buffer
	if err := report.WriteSummaryWithOptions(&out, buncheck.FormatOptions{IncludeCleanModels: true}); err != nil {
		t.Fatalf("WriteSummaryWithOptions: %v", err)
	}
	text := out.String()
	for _, want := range []string{
		"Total models checked: 3",
		"Models with issues: 2",
		"Models without issues: 1",
		"Table does not exist in database",
		"permission denied",
		"=== MODELS WITHOUT ISSUES ===",
		"[OK] sampleAutoInc",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("summary output missing %q:\n%s", want, text)
		}
	}
}

func TestCheckContextCanceledAndNilGuards(t *testing.T) {
	if _, err := buncheck.Check(context.Background(), nil, nil, buncheck.Config{}); err == nil {
		t.Error("expected error when db is nil")
	}
	if _, err := buncheck.CheckWithInspector(context.Background(), nil, nil, buncheck.Config{}); err == nil {
		t.Error("expected error when inspector is nil")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := buncheck.CheckWithInspector(ctx, &fakeInspector{}, []any{(*sampleAutoInc)(nil)}, buncheck.Config{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got error %v, want context.Canceled", err)
	}
}
