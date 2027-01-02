package driver

import (
	"context"
	"slices"
	"strings"
	"text/template"

	"github.com/neilotoole/sq/internal/headerdetect"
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
to detect the header. But that can be wrong, mostly if every column is text:
a header can be taken for data, or the first row of data for a header. If so,
set this option to true if there's a header, or to false if there isn't.`,
	options.TagSource,
	options.TagIngestMutate,
)

// DetectHeaderRow reports whether the first of the sample rows is a header
// row. The CSV and XLSX drivers use this. See headerdetect.Detect for how it
// decides. That can be wrong either way, mostly if every column is text and
// there are few rows. The user can set OptIngestHeader.
func DetectHeaderRow(rows [][]string) (bool, error) {
	return headerdetect.Detect(rows)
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
  $ sq config set --src @actor ingest.cache false`,
	options.TagSource,
)

// OptIngestSampleSize sets the initial sample size for document ingest.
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
	"Initial sample size for document ingest",
	`Set the initial number of rows to sample. Must be at least 1.
CSV, TSV and Excel use this sample to detect a header row.

sq infers column types from the sample and widens columns as needed
when inserting later rows.`,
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
  .Recurrence   nth recurrence of the column name in the header row

For a unique column name, e.g. "first_name" above, ".Recurrence" will be 0.
For duplicate column names, ".Recurrence" will be 0 for the first instance,
then 1 for the next instance, and so on. If another column already has the
resulting name, ".Recurrence" increases until the name is free. It increases
at most as many times as there are columns.`,
	options.TagSource,
	options.TagIngestMutate,
)

// MungeIngestColNames transforms ingest data column names, per the template
// defined in the option driver.OptIngestColRename found on the context.
// It is the ingest counterpart of MungeResultColNames.
//
// For example, given a CSV file with header [actor_id, first_name, actor_id],
// the columns might be renamed to [actor_id, first_name, actor_id_1].
// If two names are still the same after that, .Recurrence is increased for the
// later one until its name is free.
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

	cols := newColumnRenameData(ogColNames)
	if colNames, err = renderColNames(tpl, cols); err != nil {
		return nil, err
	}
	if err = resolveColNameCollisions(tpl, cols, colNames); err != nil {
		return nil, err
	}
	return colNames, nil
}

// resolveColNameCollisions changes colNames so that no two are the same,
// ignoring case, if tpl allows it. For example, given header [id, id, id_1],
// the default template renames the second column to "id_1" too. Increasing the
// column's Recurrence until its name is free gives [id, id_2, id_1].
//
// A column whose name was unique in the header, that is, one whose Recurrence
// is 0, takes precedence over a renamed duplicate. Among equals, the first
// column does. Each column gets as many tries as there are columns, which is
// enough if tpl gives a different name for each Recurrence. If none is free,
// such as when tpl doesn't use Recurrence, the name is left as it was.
//
// The args cols and colNames are parallel: colNames is cols rendered with tpl.
func resolveColNameCollisions(tpl *template.Template, cols []columnRenameTemplateData, colNames []string) error {
	taken := make(map[string]bool, len(cols))
	claim := func(i int, name string) bool {
		key := strings.ToLower(name)
		if taken[key] {
			return false
		}
		taken[key] = true
		colNames[i] = name
		return true
	}

	var pending []int
	for i := range cols {
		if cols[i].Recurrence > 0 || !claim(i, colNames[i]) {
			pending = append(pending, i)
		}
	}

	for _, i := range pending {
		candidate := cols[i]
		claimed := claim(i, colNames[i])
		for try := 0; !claimed && try < len(cols); try++ {
			candidate.Recurrence++
			names, err := renderColNames(tpl, []columnRenameTemplateData{candidate})
			if err != nil {
				return err
			}
			claimed = claim(i, names[0])
		}
	}
	return nil
}

// IngestColChange describes a column whose kind changes during ingest.
type IngestColChange struct {
	Name string
	From kind.Kind
	To   kind.Kind
}

// ConvertIngestBools has drvr convert the strings in the named boolean columns
// of tbl to booleans, if drvr is an IngestBoolConverter. Call it after the last
// row is written, and before the commit. It can't be done sooner: if a later
// value changes a column to text, the column must have each value as it was in
// the source, such as "TRUE" or "F".
func ConvertIngestBools(ctx context.Context, drvr SQLDriver, db sqlz.DB, tbl string, colNames []string) error {
	c, ok := drvr.(IngestBoolConverter)
	if !ok || len(colNames) == 0 {
		return nil
	}
	return c.ConvertIngestBools(ctx, db, tbl, colNames)
}

// AlterIngestColKinds applies all changes for a row before inserting it.
// When a sample contained only blanks, the column was created as Text.
// Apply the same blank handling as DefaultInsertMungeFunc. A native UUID
// column needs NULL, while a UUID stored as text can keep an empty string.
func AlterIngestColKinds(ctx context.Context, drvr SQLDriver, db sqlz.DB, tbl string,
	changes []IngestColChange, keepEmpty bool,
) error {
	dialect := drvr.Dialect()
	enquote := dialect.Enquote
	names := make([]string, len(changes))
	kinds := make([]kind.Kind, len(changes))
	for i, c := range changes {
		names[i], kinds[i] = c.Name, c.To
		if c.From != kind.Text || c.To == kind.Text || (keepEmpty && slices.Contains(dialect.TextKinds, c.To)) {
			continue
		}

		col := enquote(c.Name)
		q := "UPDATE " + enquote(tbl) + " SET " + col + " = NULL WHERE " + col + " = ''"
		if _, err := db.ExecContext(ctx, q); err != nil {
			return errz.Wrapf(err, "ingest: set blank values of column {%s.%s} to null", tbl, c.Name)
		}
	}

	if err := drvr.AlterTableColumnKinds(ctx, db, tbl, names, kinds); err != nil {
		return err
	}
	lg.FromContext(ctx).Debug("Widened column kinds to fit values after the ingest sample",
		lga.Table, tbl, lga.Col, names, lga.Kind, kinds)
	return nil
}
