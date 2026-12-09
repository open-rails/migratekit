package buncheck

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"
)

// FormatOptions customizes how Report.WriteSummaryWithOptions renders output.
type FormatOptions struct {
	// IncludeCleanModels appends a sorted list of models without issues when
	// issues are present.
	IncludeCleanModels bool
}

// WriteSummary writes a human-readable schema comparison report to w using
// default formatting options.
func (r *Report) WriteSummary(w io.Writer) error {
	return r.WriteSummaryWithOptions(w, FormatOptions{})
}

// WriteSummaryWithOptions writes a human-readable schema comparison report to w.
func (r *Report) WriteSummaryWithOptions(w io.Writer, opts FormatOptions) error {
	if r == nil {
		return nil
	}

	issueCount := r.IssueCount()
	cleanCount := len(r.Results) - issueCount

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "\n=== DATABASE SCHEMA COMPARISON SUMMARY ===\n")
	fmt.Fprintf(&buf, "Total models checked: %d\n", len(r.Results))
	if len(r.Skipped) > 0 {
		fmt.Fprintf(&buf, "Models skipped: %d\n", len(r.Skipped))
	}
	fmt.Fprintf(&buf, "Models with issues: %d\n", issueCount)
	fmt.Fprintf(&buf, "Models without issues: %d\n", cleanCount)

	if issueCount == 0 {
		fmt.Fprintf(&buf, "\nAll models are consistent with database schema.\n")
		_, err := w.Write(buf.Bytes())
		return err
	}

	fmt.Fprintf(&buf, "\n=== DETAILED ISSUES ===\n")

	for _, result := range r.Results {
		if !result.HasIssues() {
			continue
		}

		fmt.Fprintf(&buf, "\nModel: %s (Table: %s)\n", result.ModelName, result.TableName)

		if result.TableMissing {
			fmt.Fprintf(&buf, "  [FAIL] Table does not exist in database\n")
			continue
		}
		if result.Error != "" {
			fmt.Fprintf(&buf, "  [FAIL] Error: %s\n", result.Error)
			continue
		}

		if len(result.MissingInDB) > 0 {
			fmt.Fprintf(&buf, "  [FAIL] Fields in model but missing in DB:\n")
			for _, field := range result.MissingInDB {
				fmt.Fprintf(&buf, "    - %s (Go field: %s, type: %s)\n", field.ColumnName, field.FieldName, field.GoType)
			}
		}

		if len(result.MissingInModel) > 0 {
			fmt.Fprintf(&buf, "  [WARN] Columns in DB but missing in model:\n")
			for _, col := range result.MissingInModel {
				fmt.Fprintf(&buf, "    - %s (%s, nullable: %s)\n", col.ColumnName, col.EffectiveType(), col.IsNullable)
			}
		}

		if len(result.ScanOnlyCollisions) > 0 {
			fmt.Fprintf(&buf, "  [WARN] ScanOnly fields that have matching DB columns:\n")
			for _, item := range result.ScanOnlyCollisions {
				fmt.Fprintf(&buf, "    - %s (Go field: %s, type: %s)\n", item.Column.ColumnName, item.ModelField.FieldName, item.ModelField.GoType)
			}
		}

		if len(result.TypeMismatches) > 0 {
			fmt.Fprintf(&buf, "  [FAIL] Column type mismatches:\n")
			for _, tm := range result.TypeMismatches {
				fmt.Fprintf(&buf, "    - %s (Go field: %s %s, model type: %s, DB type: %s)\n",
					tm.ColumnName, tm.FieldName, tm.GoType, tm.ModelType, tm.DBType)
			}
		}

		if len(result.NullabilityMismatches) > 0 {
			fmt.Fprintf(&buf, "  [FAIL] Column nullability mismatches:\n")
			for _, nm := range result.NullabilityMismatches {
				fmt.Fprintf(&buf, "    - %s (Go field: %s, model nullable: %t, DB nullable: %t: %s)\n",
					nm.ColumnName, nm.FieldName, nm.ModelNullable, nm.DBNullable, nm.Reason)
			}
		}

		if result.PrimaryKeyDrift != nil {
			fmt.Fprintf(&buf, "  [FAIL] Primary key mismatch:\n")
			fmt.Fprintf(&buf, "    - model PK: [%s], DB PK: [%s]\n",
				strings.Join(result.PrimaryKeyDrift.ModelPK, ", "),
				strings.Join(result.PrimaryKeyDrift.DBPK, ", "))
		}
	}

	if opts.IncludeCleanModels && cleanCount > 0 {
		fmt.Fprintf(&buf, "\n=== MODELS WITHOUT ISSUES ===\n")
		cleanModels := make([]string, 0, cleanCount)
		for _, result := range r.Results {
			if !result.HasIssues() {
				cleanModels = append(cleanModels, result.ModelName)
			}
		}
		sort.Strings(cleanModels)
		for _, modelName := range cleanModels {
			fmt.Fprintf(&buf, "  [OK] %s\n", modelName)
		}
	}

	_, err := w.Write(buf.Bytes())
	return err
}

// String renders the default formatted summary report.
func (r *Report) String() string {
	var buf bytes.Buffer
	_ = r.WriteSummary(&buf)
	return buf.String()
}
