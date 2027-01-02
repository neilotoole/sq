package tablew

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

var _ output.MetadataWriter = (*mdWriter)(nil)

type mdWriter struct {
	tbl *table
}

// NewMetadataWriter returns a new output.MetadataWriter instance
// that outputs metadata in table format.
func NewMetadataWriter(out io.Writer, pr *output.Printing) output.MetadataWriter {
	pr = pr.Scoped(theme.ScopeTable)
	tbl := &table{out: out, pr: pr, header: true}
	w := &mdWriter{tbl: tbl}
	w.tbl.reset()
	return w
}

// DriverMetadata implements output.MetadataWriter.
func (w *mdWriter) DriverMetadata(drvrs []driver.Metadata) error {
	verbose := w.tbl.pr.Verbose
	headers := []string{"DRIVER", "DESCRIPTION"}
	if verbose {
		headers = append(headers, "USER-DEFINED", "DOC")
		w.tbl.tblImpl.SetColTrans(2, w.tbl.pr.Bool.SprintFunc())
	}
	w.tbl.tblImpl.SetHeader(headers)

	rows := make([][]string, 0, len(drvrs))
	for _, md := range drvrs {
		row := make([]string, 0, len(headers))
		row = append(row, string(md.Type), md.Description)
		if verbose {
			row = append(row, strconv.FormatBool(md.UserDefined), md.Doc)
		}
		rows = append(rows, row)
	}
	return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
}

// TableMetadata implements output.MetadataWriter.
func (w *mdWriter) TableMetadata(tblMeta *metadata.Table) error {
	if w.tbl.pr.Verbose {
		return w.doTableMetaVerbose(tblMeta)
	}

	return w.doTableMeta(tblMeta)
}

func (w *mdWriter) doTableMeta(md *metadata.Table) error {
	var headers []string
	var rows [][]string

	colNames := make([]string, len(md.Columns))
	colTypes := make([]string, len(md.Columns))

	for i, col := range md.Columns {
		colNames[i] = col.Name
		colTypes[i] = col.ColumnType
	}

	headers = []string{"NAME", "TYPE", "ROWS", "COLS"}

	w.tbl.tblImpl.SetHeader(headers)
	w.tbl.tblImpl.SetColTrans(0, w.tbl.pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(1, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(2, w.tbl.pr.Number.SprintFunc())
	w.tbl.tblImpl.SetColTrans(3, w.tbl.pr.Name.SprintFunc())

	row := []string{
		md.Name,
		md.TableType,
		formatRowCount(md.RowCount),
		w.colsCell(md, strings.Join(colNames, ", ")),
	}
	rows = append(rows, row)

	return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
}

func (w *mdWriter) doTableMetaVerbose(tblMeta *metadata.Table) error {
	return w.printTablesVerbose([]*metadata.Table{tblMeta})
}

// SourceMetadata implements output.MetadataWriter.
func (w *mdWriter) SourceMetadata(md *metadata.Source, showSchema bool) error {
	if !showSchema {
		return w.doSourceMetaNoSchema(md)
	}

	return w.doSourceMetaFull(md)
}

func (w *mdWriter) doSourceMetaNoSchema(md *metadata.Source) error {
	headers := []string{
		"SOURCE",
		"DRIVER",
		"NAME",
		"FQ NAME",
		"SIZE",
		"LOCATION",
	}
	w.tbl.tblImpl.SetColTrans(0, w.tbl.pr.Handle.SprintFunc())
	w.tbl.tblImpl.SetColTrans(1, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(2, w.tbl.pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(3, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(4, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(5, w.tbl.pr.Muted.SprintFunc())

	row := []string{
		md.Handle,
		md.Driver.String(),
		md.Name,
		md.FQName,
		w.tbl.pr.Number.Sprint(stringz.FormatSize(md.Size)),
		w.tbl.pr.LocText()(md.Location),
	}

	w.tbl.tblImpl.SetHeader(headers)
	return w.tbl.writeRow(context.TODO(), row)
}

func (w *mdWriter) printTablesVerbose(tbls []*metadata.Table) error {
	w.tbl.reset()

	headers := []string{
		"NAME",
		"TYPE",
		"ROWS",
		"COLS",
		"NAME",
		"TYPE",
		"PK",
		"AUTO",
		"FK",
		"INDEXES",
		"UNIQUE",
	}
	w.tbl.tblImpl.SetHeader(headers)
	w.tbl.tblImpl.SetColTrans(0, w.tbl.pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(1, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(2, w.tbl.pr.Number.SprintFunc())
	w.tbl.tblImpl.SetColTrans(3, w.tbl.pr.Number.SprintFunc())
	w.tbl.tblImpl.SetColTrans(4, w.tbl.pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(5, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(6, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(7, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(8, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(9, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(10, w.tbl.pr.Muted.SprintFunc())

	var rows [][]string
	var row []string

	getPK := func(col *metadata.Column) string {
		if !col.PrimaryKey {
			return ""
		}

		return w.tbl.pr.Tag.Sprint("pk")
	}

	// getAuto returns a color-styled auto-population label for col, delegating
	// label selection to commonw.ColumnAutoLabel and applying pr.Tag styling.
	// Returns "" for plain columns.
	getAuto := func(col *metadata.Column) string {
		if s := commonw.ColumnAutoLabel(col); s != "" {
			return w.tbl.pr.Tag.Sprint(s)
		}
		return ""
	}

	// formatIdxCell turns the per-column index entries into a single
	// comma-joined cell. UC-backing entries are wrapped in parens and
	// styled with [Printing.Subdued] (italic + faint) so they read as
	// secondary citizens: still visible, but visually deemphasized
	// because UNIQUE already names the same thing. PK
	// filtering happens upstream in [indexEntriesByColumn]; nothing
	// to do here for PK-backing entries.
	formatIdxCell := func(entries []indexEntry) string {
		if len(entries) == 0 {
			return ""
		}
		parts := make([]string, len(entries))
		for i, e := range entries {
			if e.backing {
				parts[i] = w.tbl.pr.Hint.Sprint("(" + e.name + ")")
			} else {
				parts[i] = e.name
			}
		}
		return strings.Join(parts, ", ")
	}

	for _, tbl := range tbls {
		// Build per-column lookups for FKs, indexes, and unique
		// constraints so each column row can list the entries it
		// participates in. PK-backing indexes are dropped (the PK
		// column already conveys that information); UC-backing
		// indexes are kept but tagged so the renderer can mute them.
		// See [indexEntriesByColumn] for the full pairing rules.
		fkByCol := outgoingFKByColumn(tbl)
		idxByCol := indexEntriesByColumn(tbl)
		ucByCol := uniqueNamesByColumn(tbl)

		// Tables with no visible columns (e.g. an empty view, or a
		// SQLite virtual table whose schema isn't reflected through
		// pragma_table_info) would otherwise index out of range on the
		// header row below. Emit a single summary row and continue.
		if len(tbl.Columns) == 0 {
			rows = append(rows, []string{
				tbl.Name,
				tbl.TableType,
				formatRowCount(tbl.RowCount),
				w.colsCell(tbl, "0"),
				"", "", "", "", "", "", "",
			})
			continue
		}

		row = []string{
			tbl.Name,
			tbl.TableType,
			formatRowCount(tbl.RowCount),
			w.colsCell(tbl, strconv.Itoa(len(tbl.Columns))),
			tbl.Columns[0].Name,
			cmp.Or(tbl.Columns[0].ColumnType, tbl.Columns[0].BaseType),
			getPK(tbl.Columns[0]),
			getAuto(tbl.Columns[0]),
			formatFKRefs(fkByCol[tbl.Columns[0].Name]),
			formatIdxCell(idxByCol[tbl.Columns[0].Name]),
			strings.Join(ucByCol[tbl.Columns[0].Name], ", "),
		}

		rows = append(rows, row)

		for i := 1; i < len(tbl.Columns); i++ {
			row = []string{
				"",
				"",
				"",
				"",
				tbl.Columns[i].Name,
				cmp.Or(tbl.Columns[i].ColumnType, tbl.Columns[i].BaseType),
				getPK(tbl.Columns[i]),
				getAuto(tbl.Columns[i]),
				formatFKRefs(fkByCol[tbl.Columns[i].Name]),
				formatIdxCell(idxByCol[tbl.Columns[i].Name]),
				strings.Join(ucByCol[tbl.Columns[i].Name], ", "),
			}
			rows = append(rows, row)
		}
	}

	if err := w.tbl.appendRowsAndRenderAll(context.TODO(), rows); err != nil {
		return err
	}
	return w.printErrorDefinitions(tbls)
}

// printErrorDefinitions prints the declaration of each table in tbls that
// couldn't be read (see [metadata.Table.Error]). It may be the only
// description of the table that's available.
func (w *mdWriter) printErrorDefinitions(tbls []*metadata.Table) error {
	pr := w.tbl.pr
	for _, tbl := range tbls {
		if tbl.Error == "" || tbl.Definition == "" {
			continue
		}
		if _, err := fmt.Fprintf(w.tbl.out, "\n%s: %s\n", pr.Name.Sprint(stringz.Printable(tbl.Name)),
			pr.Muted.Sprint(stringz.Printable(tbl.Definition))); err != nil {
			return errz.Err(err)
		}
	}
	return nil
}

// colsCell returns the COLS cell for tbl: the reason that the table couldn't
// be read, if it has one, or else cols.
func (w *mdWriter) colsCell(tbl *metadata.Table, cols string) string {
	if tbl.Error == "" {
		return cols
	}
	return w.tbl.pr.Error.Sprint(stringz.Printable(tbl.Error))
}

// outgoingFKByColumn returns a column-name → []*ForeignKey lookup for
// tbl, preserving the order each column was encountered in
// [FKGroup.Outgoing]. For composite FKs each member column lists the
// same FK pointer; for a column that participates in multiple
// outgoing FK constraints (unusual but valid), every entry is kept
// so the renderer can show all of them. Returns nil if the table has
// no outgoing FKs.
func outgoingFKByColumn(tbl *metadata.Table) map[string][]*metadata.ForeignKey {
	if tbl.FK == nil || len(tbl.FK.Outgoing) == 0 {
		return nil
	}
	out := make(map[string][]*metadata.ForeignKey, len(tbl.Columns))
	for _, fk := range tbl.FK.Outgoing {
		if fk == nil {
			continue
		}
		for _, colName := range fk.Columns {
			out[colName] = append(out[colName], fk)
		}
	}
	return out
}

// formatFKRef returns a short human-readable description of fk, of
// the form "ref_table(ref_col)" — or for composite FKs,
// "ref_table(ref_col1, ref_col2)". Cross-schema and cross-catalog
// references are qualified ("ref_schema.ref_table(...)" or
// "ref_catalog.ref_schema.ref_table(...)"); same-source references
// stay unqualified because LinkForeignKeys clears RefCatalog /
// RefSchema when they match the owning Source's catalog / schema.
// Returns the empty string when fk is nil.
func formatFKRef(fk *metadata.ForeignKey) string {
	if fk == nil {
		return ""
	}
	target := fk.RefTable
	if fk.RefSchema != "" {
		target = fk.RefSchema + "." + target
	}
	if fk.RefCatalog != "" {
		target = fk.RefCatalog + "." + target
	}
	return target + "(" + strings.Join(fk.RefColumns, ", ") + ")"
}

// formatFKRefs joins one or more [formatFKRef] outputs with ", ".
// Returns the empty string when fks is empty so the table cell stays
// blank for columns with no outgoing FK participation.
func formatFKRefs(fks []*metadata.ForeignKey) string {
	if len(fks) == 0 {
		return ""
	}
	parts := make([]string, 0, len(fks))
	for _, fk := range fks {
		if s := formatFKRef(fk); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

// indexEntry represents an index in the INDEXES column. If the index
// backs a constraint listed under UNIQUE, the renderer puts the index
// name in parentheses and uses [Printing.Subdued].
type indexEntry struct {
	name    string
	backing bool
}

// indexEntriesByColumn returns a column-name → []indexEntry lookup
// for tbl. PK-backing indexes are filtered (the PK column already
// conveys that information); every other physical index appears in
// the result, with backing=true marking the one that backs each
// declared [metadata.UniqueConstraint].
//
// Pairing rules:
//
//   - PK-backing indexes (idx.Primary) are dropped: their existence
//     is conveyed by the PK column, so listing them in INDEXES adds
//     nothing.
//   - UC-backing pairing prefers a unique index whose name matches the
//     constraint's name, then falls back to the first unbound unique
//     index over the same columns. The fallback handles databases
//     that auto-name the backing index (e.g. SQLite's
//     sqlite_autoindex_* entries).
//   - At most one matching unique index is bound per UC. A schema
//     may legitimately carry multiple unique indexes over the same
//     columns (e.g. a UNIQUE constraint plus a manually-created
//     CREATE UNIQUE INDEX); only the one acting as the constraint's
//     backing gets backing=true. The rest stay as plain entries.
//   - A user-declared unique index whose columns don't match any
//     declared UC — e.g. CREATE UNIQUE INDEX foo ON t(x) without a
//     matching CONSTRAINT bar UNIQUE (x) — gets backing=false.
//
// JSON / YAML output keeps the full [Table.Indexes] slice unmodified;
// the muting and PK filtering are opinionated to the text renderer.
//
// Order across indexes follows their order in tbl.Indexes.
func indexEntriesByColumn(tbl *metadata.Table) map[string][]indexEntry {
	if len(tbl.Indexes) == 0 {
		return nil
	}

	// \x00 as the join separator can't appear in any real SQL
	// identifier, so the keys are collision-free.
	type ucKey struct {
		name string
		cols string
	}
	ucKeys := make([]ucKey, 0, len(tbl.UniqueConstraints))
	for _, uc := range tbl.UniqueConstraints {
		if uc == nil {
			continue
		}
		ucKeys = append(ucKeys, ucKey{
			name: uc.Name,
			cols: strings.Join(uc.Columns, "\x00"),
		})
	}
	ucMatched := make([]bool, len(ucKeys))
	isUCBacking := make(map[*metadata.Index]bool)

	// First pass: bind indexes whose name matches the constraint's name.
	// A schema such as SQLite's `email TEXT UNIQUE` plus `CREATE UNIQUE
	// INDEX idx_solo_unique ON uc(email)` reports the user-created index
	// before sqlite_autoindex_uc_1; matching by name picks the actual
	// backing index regardless of list order.
	for i, ucK := range ucKeys {
		for _, idx := range tbl.Indexes {
			if idx == nil || idx.Primary || !idx.Unique || isUCBacking[idx] {
				continue
			}
			if idx.Name != ucK.name || strings.Join(idx.Columns, "\x00") != ucK.cols {
				continue
			}
			isUCBacking[idx] = true
			ucMatched[i] = true
			break
		}
	}

	// Second pass: for constraints with no name-matching index, keep the
	// column-set fallback so auto-named backing indexes still pair up.
	for i, ucK := range ucKeys {
		if ucMatched[i] {
			continue
		}
		for _, idx := range tbl.Indexes {
			if idx == nil || idx.Primary || !idx.Unique || isUCBacking[idx] {
				continue
			}
			if strings.Join(idx.Columns, "\x00") != ucK.cols {
				continue
			}
			isUCBacking[idx] = true
			ucMatched[i] = true
			break
		}
	}

	out := make(map[string][]indexEntry, len(tbl.Columns))
	for _, idx := range tbl.Indexes {
		if idx == nil || idx.Primary {
			continue
		}
		entry := indexEntry{name: idx.Name, backing: isUCBacking[idx]}
		for _, colName := range idx.Columns {
			if colName == "" {
				// Expression key position (sentinel): no real column to
				// attach to. The column-oriented text view can't show
				// expression keys; JSON/YAML carry the full arity.
				continue
			}
			out[colName] = append(out[colName], entry)
		}
	}
	return out
}

// uniqueNamesByColumn returns a column-name → []constraintName lookup
// for tbl. Composite constraints show under each member column.
func uniqueNamesByColumn(tbl *metadata.Table) map[string][]string {
	if len(tbl.UniqueConstraints) == 0 {
		return nil
	}
	out := make(map[string][]string, len(tbl.Columns))
	for _, uc := range tbl.UniqueConstraints {
		if uc == nil {
			continue
		}
		for _, colName := range uc.Columns {
			out[colName] = append(out[colName], uc.Name)
		}
	}
	return out
}

func (w *mdWriter) printTables(tables []*metadata.Table) error {
	w.tbl.reset()

	headers := []string{"NAME", "TYPE", "ROWS", "COLS"}
	w.tbl.tblImpl.SetHeader(headers)
	w.tbl.tblImpl.SetColTrans(0, w.tbl.pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(1, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(2, w.tbl.pr.Number.SprintFunc())
	w.tbl.tblImpl.SetColTrans(3, w.tbl.pr.Muted.SprintFunc())

	var rows [][]string
	var row []string

	for _, tbl := range tables {
		colNames := make([]string, len(tbl.Columns))

		for i, col := range tbl.Columns {
			colNames[i] = col.Name
		}

		row = []string{
			tbl.Name,
			tbl.TableType,
			formatRowCount(tbl.RowCount),
			w.colsCell(tbl, w.tbl.pr.Name.Sprint(strings.Join(colNames, ", "))),
		}

		rows = append(rows, row)
	}

	return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
}

func (w *mdWriter) doSourceMetaFull(md *metadata.Source) error {
	var headers []string
	var row []string

	headers = []string{
		"SOURCE",
		"DRIVER",
		"NAME",
		"FQ NAME",
		"SIZE",
		"TABLES",
		"VIEWS",
		"LOCATION",
	}
	w.tbl.tblImpl.SetColTrans(0, w.tbl.pr.Handle.SprintFunc())
	w.tbl.tblImpl.SetColTrans(1, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(2, w.tbl.pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(3, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(4, w.tbl.pr.Muted.SprintFunc())
	w.tbl.tblImpl.SetColTrans(5, w.tbl.pr.Number.SprintFunc())
	w.tbl.tblImpl.SetColTrans(6, w.tbl.pr.Number.SprintFunc())
	w.tbl.tblImpl.SetColTrans(7, w.tbl.pr.Muted.SprintFunc())

	row = []string{
		md.Handle,
		md.Driver.String(),
		md.Name,
		md.FQName,
		w.tbl.pr.Number.Sprint(stringz.FormatSize(md.Size)),
		strconv.FormatInt(md.TableCount, 10),
		strconv.FormatInt(md.ViewCount, 10),
		w.tbl.pr.LocText()(md.Location),
	}

	w.tbl.tblImpl.SetHeader(headers)
	if err := w.tbl.writeRow(context.TODO(), row); err != nil {
		return err
	}

	if len(md.Tables) == 0 {
		return nil
	}

	fmt.Fprintln(w.tbl.out)
	w.tbl.reset()

	// Sort by type (view/table) and name
	slices.SortFunc(md.Tables, func(a, b *metadata.Table) int {
		if a.TableType == b.TableType {
			return cmp.Compare(a.Name, b.Name)
		}

		return cmp.Compare(a.TableType, b.TableType)
	})

	if w.tbl.pr.Verbose {
		return w.printTablesVerbose(md.Tables)
	}

	return w.printTables(md.Tables)
}

// DBProperties implements output.MetadataWriter.
func (w *mdWriter) DBProperties(props map[string]any) error {
	if len(props) == 0 {
		return nil
	}

	// For nested values, we make use of yamlw's rendering.
	yamlPr := w.tbl.pr.Clone()
	yamlPr.Key = yamlPr.Muted

	headers := []string{"KEY", "VALUE"}
	w.tbl.tblImpl.SetHeader(headers)
	w.tbl.tblImpl.SetColTrans(0, w.tbl.pr.Key.SprintFunc())

	rows := make([][]string, 0, len(props))

	keys := lo.Keys(props)
	slices.Sort(keys)
	for _, key := range keys {
		val, ok := props[key]
		if !ok || val == nil {
			continue
		}

		var row []string

		// Most properties have scalar values. However, some are nested
		// arrays of maps (I'm looking at you, SQLite). YAML output is preferred
		// for this sort of nested structure, but we'll hack an ugly solution
		// here for text output.
		switch val := val.(type) {
		case map[string]any:
			s := fmt.Sprintf("%v", val)
			row = []string{key, s}
		case []any:
			var elements []string

			for _, item := range val {
				switch item := item.(type) {
				case map[string]any:
					s, err := yamlw.MarshalToString(yamlPr, item)
					if err != nil {
						return err
					}

					s = strings.ReplaceAll(s, "\n", "  ")
					elements = append(elements, s)
				case []string:
					s := strings.Join(item, " ")
					elements = append(elements, s)
				default:
					// Properties have no declared kind: the value's Go type
					// picks the style.
					s := w.tbl.renderResultCell(kind.Unknown, item)
					elements = append(elements, s)
				}
			}

			row = []string{key, strings.Join(elements, "\n")}
		default:
			s := w.tbl.renderResultCell(kind.Unknown, val)
			row = []string{key, s}
		}

		rows = append(rows, row)
	}

	return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
}

// Catalogs implements output.MetadataWriter.
func (w *mdWriter) Catalogs(currentCatalog string, catalogs []string) error {
	if len(catalogs) == 0 {
		return nil
	}
	pr := w.tbl.pr

	if !pr.Verbose {
		if pr.ShowHeader {
			headers := []string{"CATALOG"}
			w.tbl.tblImpl.SetHeader(headers)
		}
		w.tbl.tblImpl.SetColTrans(0, pr.Name.SprintFunc())

		var rows [][]string
		for _, catalog := range catalogs {
			if catalog == currentCatalog {
				catalog = pr.Active.Sprint(catalog)
			}
			rows = append(rows, []string{catalog})
		}
		return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
	}

	// Verbose mode
	if pr.ShowHeader {
		headers := []string{"CATALOG", "ACTIVE"}
		w.tbl.tblImpl.SetHeader(headers)
	}

	w.tbl.tblImpl.SetColTrans(0, pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(1, pr.Tag.SprintFunc())

	var rows [][]string
	for _, catalog := range catalogs {
		var active string
		if catalog == currentCatalog {
			catalog = pr.Active.Sprint(catalog)
			active = pr.Tag.Sprint("active")
		}
		rows = append(rows, []string{catalog, active})
	}
	return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
}

// Schemata implements output.MetadataWriter.
func (w *mdWriter) Schemata(currentSchema string, schemas []*metadata.Schema) error {
	if len(schemas) == 0 {
		return nil
	}
	pr := w.tbl.pr
	if !pr.Verbose {
		if pr.ShowHeader {
			headers := []string{"SCHEMA"}
			w.tbl.tblImpl.SetHeader(headers)
		}
		w.tbl.tblImpl.SetColTrans(0, pr.Name.SprintFunc())
		var rows [][]string
		for _, schema := range schemas {
			s := schema.Name
			if schema.Name == currentSchema {
				s = pr.Active.Sprint(s)
			}
			rows = append(rows, []string{s})
		}
		return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
	}

	// Verbose mode
	if pr.ShowHeader {
		headers := []string{"SCHEMA", "CATALOG", "OWNER", "ACTIVE"}
		w.tbl.tblImpl.SetHeader(headers)
	}

	w.tbl.tblImpl.SetColTrans(0, pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(1, pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(2, pr.Name.SprintFunc())
	w.tbl.tblImpl.SetColTrans(3, pr.Tag.SprintFunc())

	var rows [][]string
	for _, schema := range schemas {
		row := []string{schema.Name, schema.Catalog, schema.Owner, ""}

		if schema.Name == currentSchema {
			row[0] = pr.Active.Sprint(row[0])
			row[3] = "active"
		}
		rows = append(rows, row)
	}
	return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
}

// formatRowCount returns the ROWS cell for rowCount: empty for an unknown
// count (-1), as documented on [metadata.Table.RowCount].
func formatRowCount(rowCount int64) string {
	if rowCount < 0 {
		return ""
	}
	return strconv.FormatInt(rowCount, 10)
}
