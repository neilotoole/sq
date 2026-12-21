package driver

import (
	"context"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/templatez"
)

// OptIngestHeader specifies whether ingested data has a header row or not.
// If not set, the ingester *may* try to detect if the input has a header.
var OptIngestHeader = options.NewBool(
	"ingest.header",
	nil,
	false,
	"Ingest data has a header row",
	`Specifies whether ingested data has a header row or not.
If not set, the ingester *may* try to detect if the input has a header.
Generally it is best to leave this option unset and allow the ingester
to detect the header.`,
	options.TagSource,
	options.TagIngestMutate,
)

// HeaderDetectKind returns the kind that header row detection compares in
// place of k. CSV and XLSX detect a header row by comparing column kinds
// detected with and without the first row: CSV uses the first row alone,
// XLSX uses all the sample rows. Some kinds differ without the first row
// being a header: kind.UUID counts as kind.Text, and kind.Int and
// kind.Decimal count as kind.Float. Otherwise a headerless first row with a
// UUID where later rows have free text, or a whole number where later rows
// have decimals, could be taken for a header and lost. Every other kind is
// returned as is. The result is for comparison only; it is not a column's
// ingest kind.
func HeaderDetectKind(k kind.Kind) kind.Kind {
	switch k { //nolint:exhaustive
	case kind.UUID:
		return kind.Text
	case kind.Int, kind.Decimal:
		return kind.Float
	default:
		return k
	}
}

// OptIngestCache specifies whether ingested data is cached or not.
var OptIngestCache = options.NewBool(
	"ingest.cache",
	&options.Flag{
		Name:   "no-cache",
		Invert: true,
		Usage:  "Don't cache ingest data",
	},
	true,
	"Cache ingest data",
	`Specifies whether ingested data is cached or not, on a default or per-source
basis. When data is ingested from a document source, it is stored in a cache DB.
Subsequent uses of that same source will use that cached DB instead of ingesting
the data again, unless this option is set to false, in which case, the data is
ingested each time. The data of a remote source is also ingested each time if
download.cache is false.

  # Set default ingest caching behavior
  $ sq config set ingest.cache false

  # Set ingest caching behavior for a specific source
  $ sq config set --src @sakila ingest.cache false`,
	options.TagSource,
)

// OptIngestSampleSize specifies the number of samples that a detector
// should take to determine ingest data type. It must be at least 1.
var OptIngestSampleSize = options.NewInt(
	"ingest.sample-size",
	nil,
	256,
	func(i int) error {
		if i < 1 {
			return errz.Errorf("invalid value for {ingest.sample-size}: %d: must be at least 1", i)
		}
		return nil
	},
	"Ingest data sample size for type detection",
	`Specify the number of samples that a detector should take to determine type.
Must be at least 1. A value after the sample that doesn't fit its column's
type changes the column to a type that fits, for example from int to decimal.`,
	options.TagSource,
	options.TagIngestMutate,
)

// OptIngestColRename transforms a column name in ingested data.
var OptIngestColRename = options.NewString(
	"ingest.column.rename",
	nil,
	"{{.Name}}{{with .Recurrence}}_{{.}}{{end}}",
	func(s string) error {
		return templatez.ValidTemplate("ingest.column.rename", s)
	},
	"Template to rename ingest columns",
	`This Go text template is executed on ingested column names.
Its primary purpose is to rename duplicate header column names in the
ingested data. For example, given a CSV file with header row:

  actor_id, first_name, actor_id

The default template renames the columns to:

  actor_id, first_name, actor_id_1

The fields available in the template are:

  .Name         column header name
  .Index        zero-based index of the column in the header row
  .Alpha        alphabetical index of the column, e.g. [A, B ... Z, AA, AB]
  .Recurrence   nth recurrence of the colum name in the header row

For a unique column name, e.g. "first_name" above, ".Recurrence" will be 0.
For duplicate column names, ".Recurrence" will be 0 for the first instance,
then 1 for the next instance, and so on.`,
	options.TagSource,
	options.TagIngestMutate,
)

// MungeIngestColNames transforms ingest data column names, per the template
// defined in the option driver.OptIngestColRename found on the context.
// It is the ingest counterpart of MungeResultColNames.
//
// For example, given a CSV file with header [actor_id, first_name, actor_id],
// the columns might be renamed to [actor_id, first_name, actor_id_1].
//
// MungeIngestColNames should be invoked by each ingester impl that may
// encounter duplicate col names in the ingest data.
func MungeIngestColNames(ctx context.Context, ogColNames []string) (colNames []string, err error) {
	if len(ogColNames) == 0 {
		return ogColNames, nil
	}

	o := options.FromContext(ctx)
	tplText := OptIngestColRename.Get(o)
	if tplText == "" {
		return ogColNames, nil
	}

	tpl, err := templatez.NewTemplate(OptIngestColRename.Key(), tplText)
	if err != nil {
		return nil, errz.Wrap(err, "config: ")
	}

	return doMungeColNames(tpl, ogColNames)
}

// WidenIngestColKinds alters the kind of each column of table tbl in db that
// w reports as widened, after the ingest into tbl has finished. The elements
// of colNames are tbl's column names, in the order of the values that were
// passed to w.
//
// An ingester detects column kinds from a sample of the data, creates the
// table, and then inserts every row. A value after the sample can then be
// inserted into a column that it doesn't fit, such as 1.5 into an int column.
// The ingest cache DB (SQLite) stores such a value, as it accepts any value in
// any column, but reading it back as the column's kind fails. Altering the
// column to the kind that fits every value fixes that.
//
// The input is read once, as a stream, so the values inserted before the
// column widened keep any conversion to the sampled kind: "0001" inserted
// into an int column is stored as 1, and becomes "1" in a text column.
func WidenIngestColKinds(ctx context.Context, drvr SQLDriver, db sqlz.DB, tbl string, colNames []string,
	w *kind.Widener,
) error {
	cols, kinds, err := w.Widened()
	if err != nil || len(cols) == 0 {
		return err
	}

	names := make([]string, len(cols))
	from := make([]kind.Kind, len(cols))
	for i, col := range cols {
		if col >= len(colNames) {
			return errz.Errorf("ingest: widen column kinds: no name for column %d of table {%s}", col, tbl)
		}
		names[i] = colNames[col]
		from[i] = w.Kind(col)
	}

	if err = AlterIngestColKinds(ctx, drvr, db, tbl, names, from, kinds); err != nil {
		return err
	}

	lg.FromContext(ctx).Debug("Widened column kinds to fit values after the ingest sample",
		lga.Table, tbl, lga.Col, names, lga.Kind, kinds)
	return nil
}

// AlterIngestColKinds alters the kind of each column of table tbl in db named
// in colNames, from the kind at the same index of from, to the kind at the
// same index of to, after values have been ingested into tbl.
//
// A blank string in a column that changes from Text to Int, Float or Decimal
// is first set to NULL. An ingester inserts a blank value into a column of
// such a kind as NULL, so the column holds what it would have held had it been
// of that kind from the start. Otherwise, reading the blank back as a number
// would fail.
func AlterIngestColKinds(ctx context.Context, drvr SQLDriver, db sqlz.DB, tbl string,
	colNames []string, from, to []kind.Kind,
) error {
	if len(from) != len(colNames) || len(to) != len(colNames) {
		return errz.Errorf("ingest: alter column kinds of table {%s}: mismatched count of columns and kinds", tbl)
	}

	enquote := drvr.Dialect().Enquote
	for i, colName := range colNames {
		if from[i] != kind.Text {
			continue
		}

		switch to[i] { //nolint:exhaustive
		case kind.Int, kind.Float, kind.Decimal:
		default:
			continue
		}

		col := enquote(colName)
		q := "UPDATE " + enquote(tbl) + " SET " + col + " = NULL WHERE " + col + " = ''"
		if _, err := db.ExecContext(ctx, q); err != nil {
			return errz.Wrapf(err, "ingest: set blank values of column {%s.%s} to null", tbl, colName)
		}
	}

	return drvr.AlterTableColumnKinds(ctx, db, tbl, colNames, to)
}
