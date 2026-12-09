package buncheck

import (
	"database/sql/driver"
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

var (
	timeReflectType   = reflect.TypeOf(time.Time{})
	jsonRawReflectTyp = reflect.TypeOf(json.RawMessage{})
	valuerReflectType = reflect.TypeOf((*driver.Valuer)(nil)).Elem()
)

// NormalizeSQLType canonicalizes PostgreSQL and Bun SQL type names so aliases
// such as "timestamp with time zone" / "timestamptz", "int4" / "integer",
// "character varying(255)" / "varchar", and "_text" / "text[]" compare equal.
func NormalizeSQLType(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "pg_catalog.")
	s = strings.Trim(s, "\"")

	// PostgreSQL udt_name array convention: leading underscore (e.g. "_text", "_int8").
	if strings.HasPrefix(s, "_") && len(s) > 1 && !strings.HasSuffix(s, "[]") {
		elem := NormalizeSQLType(s[1:])
		if elem != "" {
			return elem + "[]"
		}
	}

	// Trailing "[]" or " array" suffix.
	if strings.HasSuffix(s, "[]") {
		elem := NormalizeSQLType(strings.TrimSpace(strings.TrimSuffix(s, "[]")))
		if elem != "" {
			return elem + "[]"
		}
	}
	if strings.HasSuffix(s, " array") {
		elem := NormalizeSQLType(strings.TrimSpace(strings.TrimSuffix(s, " array")))
		if elem != "" {
			return elem + "[]"
		}
	}

	// Collapse internal whitespace.
	s = strings.Join(strings.Fields(s), " ")

	// Strip length/precision modifiers like varchar(255), numeric(10,2), timestamp(6) with time zone.
	base := stripTypeModifiers(s)

	switch base {
	case "bool", "boolean":
		return "boolean"
	case "int2", "smallint", "smallserial", "serial2":
		return "smallint"
	case "int", "int4", "integer", "serial", "serial4":
		return "integer"
	case "int8", "bigint", "bigserial", "serial8":
		return "bigint"
	case "float4", "real":
		return "real"
	case "float8", "double precision", "double":
		return "double precision"
	case "numeric", "decimal":
		return "numeric"
	case "varchar", "character varying":
		return "varchar"
	case "char", "character", "bpchar":
		return "char"
	case "text":
		return "text"
	case "citext":
		return "citext"
	case "bytea":
		return "bytea"
	case "uuid":
		return "uuid"
	case "json":
		return "json"
	case "jsonb":
		return "jsonb"
	case "timestamptz", "timestamp with time zone":
		return "timestamptz"
	case "timestamp", "timestamp without time zone":
		return "timestamp"
	case "timetz", "time with time zone":
		return "timetz"
	case "time", "time without time zone":
		return "time"
	case "date":
		return "date"
	case "interval":
		return "interval"
	case "inet":
		return "inet"
	case "cidr":
		return "cidr"
	case "macaddr":
		return "macaddr"
	default:
		return base
	}
}

func stripTypeModifiers(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteByte(s[i])
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// InferSQLType infers a normalized PostgreSQL type from a Go reflect.Type.
// Returns "" when the SQL type cannot be reliably inferred without an explicit
// bun:"type:..." tag.
func InferSQLType(t reflect.Type) string {
	if t == nil {
		return ""
	}
	t = unwrapPtr(t)

	if t == jsonRawReflectTyp {
		return "jsonb"
	}
	if isTimeType(t) {
		return "timestamptz"
	}
	if isUUIDType(t) || isNullUUIDType(t) {
		return "uuid"
	}
	if isDecimalType(t) {
		return "numeric"
	}
	if typ, ok := inferSQLNullType(t); ok {
		return typ
	}

	switch t.Kind() {
	case reflect.Bool:
		return "boolean"
	case reflect.Int8, reflect.Int16, reflect.Uint8:
		return "smallint"
	case reflect.Int32, reflect.Uint16:
		return "integer"
	case reflect.Int, reflect.Int64, reflect.Uint, reflect.Uint32, reflect.Uint64:
		return "bigint"
	case reflect.Float32:
		return "real"
	case reflect.Float64:
		return "double precision"
	case reflect.String:
		return "text"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 && t.Elem().PkgPath() == "" {
			return "bytea"
		}
		return "jsonb"
	case reflect.Map:
		return "jsonb"
	case reflect.Struct:
		// Custom Valuer types (outside well-known types above) can serialize to
		// arbitrary SQL types; leave unknown unless tagged with type:...
		if t.Implements(valuerReflectType) || reflect.PointerTo(t).Implements(valuerReflectType) {
			return ""
		}
		return "jsonb"
	default:
		return ""
	}
}

func isTimeType(t reflect.Type) bool {
	if t == timeReflectType {
		return true
	}
	return t.Name() == "NullTime" && (t.PkgPath() == "database/sql" || strings.HasSuffix(t.PkgPath(), "/bun"))
}

func isUUIDType(t reflect.Type) bool {
	if t.Kind() != reflect.Array || t.Len() != 16 || t.Elem().Kind() != reflect.Uint8 {
		return false
	}
	return strings.EqualFold(t.Name(), "UUID")
}

func isNullUUIDType(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && strings.EqualFold(t.Name(), "NullUUID")
}

func isDecimalType(t reflect.Type) bool {
	return t.Kind() == reflect.Struct &&
		(t.Name() == "Decimal" || t.Name() == "NullDecimal") &&
		strings.Contains(t.PkgPath(), "decimal")
}

func isSQLNullType(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	if t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null") {
		return true
	}
	if strings.HasSuffix(t.PkgPath(), "/bun") && t.Name() == "NullTime" {
		return true
	}
	if isNullUUIDType(t) {
		return true
	}
	if isDecimalType(t) && t.Name() == "NullDecimal" {
		return true
	}
	return false
}

func inferSQLNullType(t reflect.Type) (string, bool) {
	if t.PkgPath() != "database/sql" {
		return "", false
	}
	switch t.Name() {
	case "NullString":
		return "text", true
	case "NullBool":
		return "boolean", true
	case "NullByte", "NullInt16":
		return "smallint", true
	case "NullInt32":
		return "integer", true
	case "NullInt64":
		return "bigint", true
	case "NullFloat64":
		return "double precision", true
	case "NullTime":
		return "timestamptz", true
	default:
		return "", false
	}
}

// TypesCompatible reports whether a normalized model SQL type is compatible
// with a normalized database SQL type. When explicit is true (the model field
// declared bun:"type:..."), exact normalized equality is required.
func TypesCompatible(modelType, dbType string, explicit bool) bool {
	m := NormalizeSQLType(modelType)
	d := NormalizeSQLType(dbType)
	if m == "" || d == "" {
		return true
	}
	if m == d {
		return true
	}
	if explicit {
		return false
	}

	switch m {
	case "text":
		return d == "varchar" || d == "char" || d == "citext"
	case "timestamptz":
		return d == "timestamp" || d == "date"
	case "jsonb":
		return d == "json"
	}
	return false
}

func checkColumnType(f ModelFieldInfo, col ColumnInfo) (TypeMismatch, bool) {
	rawDB := col.EffectiveType()
	dbNorm := NormalizeSQLType(rawDB)
	if dbNorm == "" {
		return TypeMismatch{}, false
	}

	explicit := f.SQLType != ""
	modelRaw := f.SQLType
	if !explicit {
		modelRaw = f.InferredType
	}
	modelNorm := NormalizeSQLType(modelRaw)
	if modelNorm == "" {
		return TypeMismatch{}, false
	}

	if TypesCompatible(modelNorm, dbNorm, explicit) {
		return TypeMismatch{}, false
	}

	if !explicit {
		// Idiomatic Go↔PostgreSQL equivalences when no explicit bun:"type:..." tag is set:
		// 1. Go `int` / `*int` is routinely backed by either `integer` or `bigint`.
		if (f.GoType == "int" || f.GoType == "*int") && (dbNorm == "integer" || dbNorm == "bigint") {
			return TypeMismatch{}, false
		}
		// 2. Named string types (e.g. enum wrappers) commonly back PostgreSQL USER-DEFINED enums.
		if f.GoKind == "string" && strings.EqualFold(strings.TrimSpace(col.DataType), "USER-DEFINED") {
			return TypeMismatch{}, false
		}
		// 3. Go slices without `bun:",array"` may be stored as JSON/JSONB or PG arrays.
		if f.GoKind == "slice" && !f.IsArray && strings.HasSuffix(dbNorm, "[]") {
			return TypeMismatch{}, false
		}
	}

	return TypeMismatch{
		ColumnName: f.ColumnName,
		FieldName:  f.FieldName,
		GoType:     f.GoType,
		ModelType:  modelNorm,
		DBType:     dbNorm,
		RawDBType:  rawDB,
	}, true
}
