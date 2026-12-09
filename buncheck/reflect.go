package buncheck

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// InspectModel extracts table metadata and mapped fields from a Bun model
// struct (passed as a value, pointer, or typed nil pointer).
func InspectModel(model any, defaultSchema string) (ModelSpec, error) {
	if model == nil {
		return ModelSpec{}, errors.New("buncheck: model is nil")
	}

	modelType := reflect.TypeOf(model)
	for modelType.Kind() == reflect.Ptr {
		modelType = modelType.Elem()
	}
	if modelType.Kind() != reflect.Struct {
		return ModelSpec{}, fmt.Errorf("buncheck: model %T is not a struct", model)
	}

	if strings.TrimSpace(defaultSchema) == "" {
		defaultSchema = DefaultSchemaName
	}

	modelName := modelType.Name()
	rawTable := extractTableName(modelType)
	schema, table := splitSchemaTable(rawTable, defaultSchema)

	spec := ModelSpec{
		ModelName: modelName,
		Schema:    schema,
		Table:     table,
		FullTable: schema + "." + table,
	}

	seenCols := make(map[string]struct{})
	seenScanOnly := make(map[string]struct{})
	collectStructFields(modelType, "", seenCols, seenScanOnly, &spec.Fields, &spec.ScanOnlyFields)

	return spec, nil
}

func modelNameFallback(model any) string {
	if model == nil {
		return "<nil>"
	}
	t := reflect.TypeOf(model)
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Name() != "" {
		return t.Name()
	}
	return t.String()
}

func extractTableName(modelType reflect.Type) string {
	for i := 0; i < modelType.NumField(); i++ {
		field := modelType.Field(i)
		if !isBaseModelField(field) {
			continue
		}
		tag := parseBunTag(field.Tag.Get("bun"))
		if tbl, ok := tag.options["table"]; ok && tbl != "" {
			return tbl
		}
	}
	return camelToSnake(modelType.Name())
}

func isBaseModelField(field reflect.StructField) bool {
	if field.Name == "BaseModel" {
		return true
	}
	t := field.Type
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t.Name() == "BaseModel" && strings.HasSuffix(t.PkgPath(), "/bun")
}

func splitSchemaTable(raw, defaultSchema string) (schema, table string) {
	raw = strings.TrimSpace(raw)
	if idx := strings.IndexByte(raw, '.'); idx >= 0 {
		schema = cleanIdent(raw[:idx])
		table = cleanIdent(raw[idx+1:])
		if schema == "" {
			schema = defaultSchema
		}
		return schema, table
	}
	return defaultSchema, cleanIdent(raw)
}

func cleanIdent(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"`")
	return s
}

func collectStructFields(
	structType reflect.Type,
	prefix string,
	seenCols map[string]struct{},
	seenScanOnly map[string]struct{},
	fields *[]ModelFieldInfo,
	scanOnly *[]ModelFieldInfo,
) {
	type embeddedSpec struct {
		typ    reflect.Type
		prefix string
	}
	var embedded []embeddedSpec

	for i := 0; i < structType.NumField(); i++ {
		sf := structType.Field(i)

		if isBaseModelField(sf) {
			continue
		}

		rawTag := sf.Tag.Get("bun")
		if strings.TrimSpace(rawTag) == "-" {
			continue
		}

		tag := parseBunTag(rawTag)
		if tag.isRelationship() {
			continue
		}

		// Explicit bun:"embed:prefix_" flattens a struct field with the prefix.
		if embedPrefix, hasEmbed := tag.options["embed"]; hasEmbed {
			ft := unwrapPtr(sf.Type)
			if ft.Kind() == reflect.Struct {
				embedded = append(embedded, embeddedSpec{
					typ:    ft,
					prefix: prefix + embedPrefix,
				})
				continue
			}
		}

		// Anonymous embedded structs (except time.Time / sql.Null* / structs with
		// explicit column or type tags) are flattened just like Bun does.
		if sf.Anonymous && tag.name == "" && !tag.hasOption("type") && !tag.hasOption("column") && !tag.hasOption("scanonly") {
			ft := unwrapPtr(sf.Type)
			if ft.Kind() == reflect.Struct && !isScalarStructType(ft) {
				embedded = append(embedded, embeddedSpec{
					typ:    ft,
					prefix: prefix,
				})
				continue
			}
		}

		if !sf.IsExported() {
			continue
		}

		colName := prefix + extractColumnName(tag, sf.Name)
		info := buildFieldInfo(sf, rawTag, tag, colName)

		if info.ScanOnly {
			if _, exists := seenScanOnly[colName]; !exists {
				seenScanOnly[colName] = struct{}{}
				*scanOnly = append(*scanOnly, info)
			}
			continue
		}

		if _, exists := seenCols[colName]; !exists {
			seenCols[colName] = struct{}{}
			*fields = append(*fields, info)
		}
	}

	// Process embedded structs after direct fields so top-level fields win on collision.
	for _, emb := range embedded {
		collectStructFields(emb.typ, emb.prefix, seenCols, seenScanOnly, fields, scanOnly)
	}
}

func buildFieldInfo(sf reflect.StructField, rawTag string, tag bunTag, colName string) ModelFieldInfo {
	isPK := tag.hasOption("pk")
	autoInc := tag.hasOption("autoincrement")
	notNull := tag.hasOption("notnull") || isPK || autoInc
	nullZero := tag.hasOption("nullzero") || autoInc
	softDelete := tag.hasOption("soft_delete")
	scanOnly := tag.hasOption("scanonly")
	isArray := tag.hasOption("array")

	isPtr := sf.Type.Kind() == reflect.Ptr
	baseType := unwrapPtr(sf.Type)
	isNullType := isSQLNullType(baseType)

	sqlType := strings.TrimSpace(tag.options["type"])
	inferred := InferSQLType(sf.Type)
	if isArray && baseType.Kind() == reflect.Slice {
		if elem := InferSQLType(baseType.Elem()); elem != "" && !strings.HasSuffix(elem, "[]") {
			inferred = elem + "[]"
		}
	}

	return ModelFieldInfo{
		FieldName:     sf.Name,
		ColumnName:    colName,
		BunTag:        rawTag,
		GoType:        sf.Type.String(),
		GoKind:        baseType.Kind().String(),
		SQLType:       sqlType,
		InferredType:  inferred,
		IsPK:          isPK,
		NotNull:       notNull,
		NullZero:      nullZero,
		AutoIncrement: autoInc,
		SoftDelete:    softDelete,
		ScanOnly:      scanOnly,
		IsArray:       isArray,
		IsPointer:     isPtr,
		IsNullType:    isNullType,
	}
}

func unwrapPtr(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return t
}

func isScalarStructType(t reflect.Type) bool {
	if isTimeType(t) || isSQLNullType(t) || isDecimalType(t) {
		return true
	}
	return false
}

type bunTag struct {
	name    string
	options map[string]string
}

func parseBunTag(raw string) bunTag {
	t := bunTag{
		options: make(map[string]string),
	}
	if raw == "" {
		return t
	}
	parts := splitTagParts(raw)
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if i == 0 && !strings.Contains(part, ":") {
			t.name = part
			continue
		}
		if idx := strings.IndexByte(part, ':'); idx >= 0 {
			key := strings.TrimSpace(part[:idx])
			val := strings.TrimSpace(part[idx+1:])
			t.options[key] = val
		} else {
			t.options[part] = ""
		}
	}
	return t
}

// splitTagParts splits a bun tag on commas while respecting parentheses
// (e.g. type:numeric(10,2)) and single quotes (e.g. default:'a,b').
func splitTagParts(s string) []string {
	var parts []string
	start := 0
	parenDepth := 0
	inSingleQuote := false

	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			inSingleQuote = !inSingleQuote
		case '(':
			if !inSingleQuote {
				parenDepth++
			}
		case ')':
			if !inSingleQuote && parenDepth > 0 {
				parenDepth--
			}
		case ',':
			if !inSingleQuote && parenDepth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func (t bunTag) hasOption(name string) bool {
	_, ok := t.options[name]
	return ok
}

func (t bunTag) isRelationship() bool {
	return t.hasOption("rel") || t.hasOption("m2m")
}

func extractColumnName(tag bunTag, fieldName string) string {
	if col, ok := tag.options["column"]; ok && col != "" {
		return cleanIdent(col)
	}
	if tag.name != "" {
		return cleanIdent(tag.name)
	}
	return camelToSnake(fieldName)
}

func camelToSnake(s string) string {
	var result strings.Builder
	runes := []rune(s)

	for i, r := range runes {
		if i > 0 && r >= 'A' && r <= 'Z' {
			prevIsLower := runes[i-1] >= 'a' && runes[i-1] <= 'z'
			nextIsLower := i < len(runes)-1 && runes[i+1] >= 'a' && runes[i+1] <= 'z'
			if prevIsLower || nextIsLower {
				result.WriteByte('_')
			}
		}
		result.WriteRune(r)
	}
	return strings.ToLower(result.String())
}
