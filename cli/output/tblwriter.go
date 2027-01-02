package output

import "github.com/neilotoole/sq/libsq/driver/dialect"

// TblWriter outputs the results of "sq tbl copy" and "sq tbl truncate".
type TblWriter interface {
	// Copied outputs the result of "sq tbl copy".
	Copied(result TblCopyResult) error
	// Truncated reports that "sq tbl truncate" truncated a table. It's called
	// after each one. The implementation can write the result immediately, or
	// hold it until TruncateDone.
	Truncated(result TblTruncateResult) error
	// TruncateDone is called once after the last call to Truncated, even if
	// the command failed partway. It writes nothing if there were no results.
	TruncateDone() error
}

// The field comments below are also the descriptions in the JSON Schemas.

// TblCopyResult is the result of "sq tbl copy".
type TblCopyResult struct { //nolint:govet // The field order is that of the JSON output.
	// Target is the handle of the source that has both tables.
	Target string `json:"target"`
	// FromTable is the name of the table that was copied.
	FromTable string `json:"from_table"`
	// ToTable is the name of the new table.
	ToTable string `json:"to_table"`
	// DataCopied is true if the rows were copied, and false if only the table
	// structure was copied.
	DataCopied bool `json:"data_copied"`
	// RowsAffected is the number of rows copied. It is null if the rows weren't
	// copied, or if the database can't report a count.
	RowsAffected *int64 `json:"rows_affected"`
}

// TblTruncateResult is the result of truncating one table in
// "sq tbl truncate".
type TblTruncateResult struct { //nolint:govet // The field order is that of the JSON output.
	// Target is the handle of the source that has the table.
	Target string `json:"target"`
	// Table is the name of the table that was truncated.
	Table string `json:"table"`
	// RowsAffected is the number of rows removed. It is null if the database
	// can't report a count.
	RowsAffected *int64 `json:"rows_affected"`
}

// RowsAffected returns n as the rows_affected value of JSON output. It's nil,
// for null, if n is dialect.RowsAffectedUnsupported.
func RowsAffected(n int64) *int64 {
	if n == dialect.RowsAffectedUnsupported {
		return nil
	}
	return &n
}
