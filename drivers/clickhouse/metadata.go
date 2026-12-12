package clickhouse

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// getSourceMetadata returns metadata for the ClickHouse source, including
// database version, current database name, size, user, and optionally
// table/column metadata.
//
// Parameters:
//   - src: The source configuration
//   - db: The database connection
//   - noSchema: If true, only returns basic metadata without table details
//
// The returned metadata includes:
//   - Handle: The source handle (e.g., "@mydb")
//   - Location: The connection string
//   - Driver/DBDriver: drivertype.ClickHouse
//   - DBVersion: ClickHouse server version from version()
//   - DBProduct: "ClickHouse" plus version string
//   - Schema/Catalog/Name/FQName: Current database from currentDatabase().
//     ClickHouse uses a single "database" concept that maps to both schema
//     and catalog in sq's model.
//   - User: Current user from currentUser()
//   - Size: Total database size from system.tables
//   - Tables: Table metadata with TableCount/ViewCount (if noSchema is false)
func getSourceMetadata(ctx context.Context, src *source.Source, db sqlz.DB, noSchema bool) (*metadata.Source, error) {
	md := &metadata.Source{
		Handle:   src.Handle,
		Location: src.Location,
		Driver:   drivertype.ClickHouse,
		DBDriver: drivertype.ClickHouse,
	}

	// Get database version, current database, current user in one query.
	var version, database, user string
	err := db.QueryRowContext(ctx,
		"SELECT version(), currentDatabase(), currentUser()").
		Scan(&version, &database, &user)
	if err != nil {
		return nil, errw(err)
	}

	md.DBVersion = version
	if v, semverErr := parseSemver(md.DBVersion); semverErr != nil {
		lg.FromContext(ctx).Warn("Cannot derive db_semver from db_version",
			lga.Err, semverErr, lga.Version, md.DBVersion)
	} else {
		md.DBSemver = v
	}
	md.DBProduct = "ClickHouse " + version
	md.Schema = database
	md.Catalog = database
	md.Name = database
	md.FQName = database
	md.User = user

	// Get database size.
	var size sql.NullInt64
	err = db.QueryRowContext(ctx,
		"SELECT SUM(total_bytes) FROM system.tables WHERE database = ?",
		database).Scan(&size)
	if err != nil {
		return nil, errw(err)
	}
	if size.Valid {
		md.Size = &size.Int64
	}

	// DBProperties surfaces driver-level session/version values via the
	// shared SQLDriver helper.
	md.DBProperties, err = getDBProperties(ctx, db)
	if err != nil {
		return nil, err
	}

	if noSchema {
		return md, nil
	}

	md.Tables, err = getTablesMetadata(ctx, db, database)
	if err != nil {
		return nil, err
	}

	log := lg.FromContext(ctx)

	allChecks, err := getClickHouseCheckConstraints(ctx, db, database, "")
	if err != nil {
		return nil, err
	}
	metadata.AssignCheckConstraints(log, md.Tables, allChecks)

	allViewDefs, err := getClickHouseViewDefinitions(ctx, db, database, "")
	if err != nil {
		return nil, err
	}
	for _, tbl := range md.Tables {
		if tbl.TableType == sqlz.TableTypeView {
			tbl.ViewDefinition = allViewDefs[tbl.Name]
		}
	}

	md.RecomputeTableCounts()

	return md, nil
}

// tableRow is a row of system.tables, as a metadata scan reads it: the values
// of tableRowCols.
type tableRow struct {
	name         string
	engine       string
	sortingKey   string
	partitionKey string
	engineFull   string
	totalRows    sql.NullInt64
	totalBytes   sql.NullInt64
}

// tableRowCols is the columns of system.tables that a tableRow holds, in the
// order of tableRow.dest:
//   - name: Table name
//   - engine: ClickHouse engine type (MergeTree, View, MaterializedView, etc.)
//   - total_rows: Row count (may be approximate for some engines)
//   - total_bytes: Storage size in bytes
//   - sorting_key, partition_key, engine_full: the table's layout (see
//     buildLayout).
const tableRowCols = `name, engine, total_rows, total_bytes, sorting_key, partition_key, engine_full`

// dest returns the destinations of a scan of tableRowCols into r.
func (r *tableRow) dest() []any {
	return []any{
		&r.name, &r.engine, &r.totalRows, &r.totalBytes,
		&r.sortingKey, &r.partitionKey, &r.engineFull,
	}
}

// table returns the metadata of the table that r lists in database dbName,
// with its columns, which it reads from system.columns, and its layout.
//
// Views (engine "View" or "MaterializedView") have TableType set to
// sqlz.TableTypeView. All other engines are considered tables.
func (r *tableRow) table(ctx context.Context, db sqlz.DB, dbName string) (*metadata.Table, error) {
	tbl := &metadata.Table{
		Name:        r.name,
		FQName:      dbName + "." + r.name,
		DBTableType: r.engine,
		TableType:   tableTypeFromEngine(r.engine),
		RowCount:    r.totalRows.Int64,
	}

	if r.totalBytes.Valid {
		bytes := r.totalBytes.Int64
		tbl.Size = &bytes
	}

	cols, err := getColumnsMetadata(ctx, db, dbName, r.name)
	if err != nil {
		return nil, err
	}
	tbl.Columns = cols
	tbl.Layout = buildLayout(lg.FromContext(ctx), r.name, r.sortingKey, r.partitionKey, r.engineFull, cols)
	return tbl, nil
}

// getTablesMetadata returns metadata for all tables and views in the specified
// database, including their columns, by querying the system.tables and
// system.columns catalog tables.
//
// It reads and closes the rows of system.tables before it reads any table's
// columns, so that it needs only one connection: with conn.max-open 1, a
// columns query run while those rows are open would wait forever for a
// second connection.
//
// A table that's dropped during the scan, after the listing read it and
// before its columns are read, is omitted: see readListedTable.
func getTablesMetadata(ctx context.Context, db sqlz.DB, dbName string) ([]*metadata.Table, error) {
	const query = `SELECT ` + tableRowCols + ` FROM system.tables WHERE database = ? ORDER BY name`

	log := lg.FromContext(ctx)
	rows, err := db.QueryContext(ctx, query, dbName)
	if err != nil {
		return nil, errw(err)
	}

	var tblRows []tableRow
	for rows.Next() {
		var row tableRow
		if err = rows.Scan(row.dest()...); err != nil {
			sqlz.CloseRows(log, rows)
			return nil, errw(err)
		}
		tblRows = append(tblRows, row)
	}

	err = rows.Err()
	sqlz.CloseRows(log, rows)
	if err != nil {
		return nil, errw(err)
	}

	var tables []*metadata.Table
	for _, row := range tblRows {
		tblMeta, ok, tblErr := readListedTable(ctx, db, dbName, row)
		if tblErr != nil {
			return nil, errz.Wrapf(tblErr, "get metadata for table %s.%s", dbName, row.name)
		}
		if !ok {
			log.Warn("Table vanished during metadata scan; omitting", lga.Table, row.name)
			continue
		}

		tables = append(tables, tblMeta)
	}

	return tables, nil
}

// getTableMetadata returns metadata for a specific table, including its
// columns, by querying system.tables and system.columns.
//
// Parameters:
//   - dbName: Database name. If empty, uses currentDatabase().
//   - tblName: Table name to retrieve metadata for.
//
// Returns an error if the table does not exist or cannot be queried. The error
// is a driver.NotExistError if the table doesn't exist, including when it's
// dropped after the lookup found it and before its columns are read: see
// readListedTable.
func getTableMetadata(ctx context.Context, db sqlz.DB, dbName, tblName string) (*metadata.Table, error) {
	// If dbName is empty, use currentDatabase().
	if dbName == "" {
		err := db.QueryRowContext(ctx, "SELECT currentDatabase()").Scan(&dbName)
		if err != nil {
			return nil, errw(err)
		}
	}

	row, ok, err := readTableRow(ctx, db, dbName, tblName)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errTableNotFound(dbName, tblName)
	}

	tblMeta, ok, err := readListedTable(ctx, db, dbName, row)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errTableNotFound(dbName, tblName)
	}

	// Enrich with view definition or check constraints.
	if tblMeta.TableType == sqlz.TableTypeView {
		defs, defErr := getClickHouseViewDefinitions(ctx, db, dbName, tblName)
		if defErr != nil {
			return nil, defErr
		}
		tblMeta.ViewDefinition = defs[tblName]
	} else {
		checks, chkErr := getClickHouseCheckConstraints(ctx, db, dbName, tblName)
		if chkErr != nil {
			return nil, chkErr
		}
		tblMeta.CheckConstraints = checks
	}

	return tblMeta, nil
}

// errTableNotFound returns the driver.NotExistError for table tblName, which
// system.tables doesn't list in database dbName.
func errTableNotFound(dbName, tblName string) error {
	return driver.NewNotExistError(
		errz.Errorf("table {%s} not found in database {%s}", tblName, dbName), tblName,
	)
}

// readTableRow returns the row of system.tables for table tblName of database
// dbName. It reports ok false, and no error, if there's none. The lookup
// matches the name exactly, as ClickHouse resolves it.
func readTableRow(ctx context.Context, db sqlz.DB, dbName, tblName string,
) (row tableRow, ok bool, err error) {
	const query = `SELECT ` + tableRowCols + ` FROM system.tables WHERE database = ? AND name = ?`

	err = db.QueryRowContext(ctx, query, dbName, tblName).Scan(row.dest()...)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return tableRow{}, false, nil
	case err != nil:
		return tableRow{}, false, errw(err)
	}
	return row, true, nil
}

// readListedTable returns the metadata of the table that row lists in
// database dbName, with its columns. It reports ok false, and no error, if
// system.tables stopped listing the table after row was read, and before its
// columns were.
//
// A metadata scan reads system.tables and system.columns in separate queries,
// so another session can drop the table between the two. system.columns then
// has no rows for it, and the scan would return a table with no columns. A
// table that exists has at least one column, so if readListedTable finds no
// columns, it reads the table again, once: its row of system.tables, and then
// its columns.
//
//   - If system.tables no longer lists the table, it's gone: it was dropped,
//     or it was renamed or detached, which take its name out of system.tables
//     as a drop does.
//   - Otherwise the table is returned as the second read found it. A table
//     that was dropped and re-created under the same name, as by DROP TABLE IF
//     EXISTS followed by CREATE TABLE, has the new table's engine and columns,
//     rather than the old table's engine and no columns.
//   - If the second read finds no columns either, the table is returned with
//     none. A table can be listed and have no rows in system.columns. For
//     example, system.tables lists a table that the user has any privilege
//     on, but system.columns lists only the columns that the user has a
//     privilege on, so a user granted only SHOW TABLES on a table sees the
//     table and none of its columns.
//
// The queries aren't atomic, so the second read narrows the gap, but doesn't
// close it. A table that's dropped and re-created before its columns are
// first read is returned with the new table's columns, but with row's engine,
// row count, size and layout. The second read has the same gap between its
// two queries: a table that's dropped in it is returned with no columns, and
// one that's dropped and re-created in it, with the columns of a table newer
// than its row.
func readListedTable(ctx context.Context, db sqlz.DB, dbName string, row tableRow,
) (tbl *metadata.Table, ok bool, err error) {
	if tbl, err = row.table(ctx, db, dbName); err != nil {
		return nil, false, err
	}
	if len(tbl.Columns) > 0 {
		return tbl, true, nil
	}

	if row, ok, err = readTableRow(ctx, db, dbName, row.name); err != nil || !ok {
		return nil, false, err
	}
	if tbl, err = row.table(ctx, db, dbName); err != nil {
		return nil, false, err
	}
	return tbl, true, nil
}

// getTableColumnNames returns the names of the table's columns in ordinal
// order, querying system.columns scoped to currentDatabase().
func getTableColumnNames(ctx context.Context, db sqlz.DB, tblName string) ([]string, error) {
	const query = `SELECT name FROM system.columns
		WHERE database = currentDatabase() AND table = ?
		ORDER BY position`

	rows, err := db.QueryContext(ctx, query, tblName)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, errw(err)
		}
		names = append(names, name)
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}
	return names, nil
}

// getColumnsMetadata returns metadata for all columns in a table by querying
// the system.columns catalog table. It returns no columns, and no error, for
// a table that doesn't exist.
//
// For each column, it retrieves:
//   - name: Column name
//   - type: ClickHouse type string (e.g., "String", "Nullable(Int64)")
//   - position: Column ordinal position (1-based in ClickHouse)
//   - default_kind: Type of default (e.g., "DEFAULT", "MATERIALIZED")
//   - default_expression: Default value expression
//   - comment: Column comment
//
// The Kind field is derived from the ClickHouse type using kindFromClickHouseType.
// The Nullable field is determined using isNullableType, which checks if the
// outermost type wrapper is Nullable.
//
// Note: ClickHouse doesn't have traditional primary keys. The PrimaryKey field
// is always set to false. The ORDER BY clause in MergeTree tables defines
// sort order but not uniqueness constraints.
func getColumnsMetadata(ctx context.Context, db sqlz.DB, dbName, tblName string) ([]*metadata.Column, error) {
	const query = `
		SELECT
			name,
			type,
			position,
			default_kind,
			default_expression,
			comment
		FROM system.columns
		WHERE database = ? AND table = ?
		ORDER BY position
	`

	rows, err := db.QueryContext(ctx, query, dbName, tblName)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)

	var cols []*metadata.Column
	for rows.Next() {
		var colName, colType string
		var position int
		var defaultKind, defaultExpression, comment sql.NullString

		err = rows.Scan(&colName, &colType, &position, &defaultKind, &defaultExpression, &comment)
		if err != nil {
			return nil, errw(err)
		}

		col := &metadata.Column{
			Name:         colName,
			Position:     int64(position),
			BaseType:     baseTypeFromClickHouseType(colType),
			Kind:         kindFromClickHouseType(colType),
			ColumnType:   colType,
			DefaultValue: defaultExpression.String,
			// Use isNullableType (not isNullableTypeUnwrapped) because system.columns
			// reports the declared type directly. If a column is declared as
			// LowCardinality(Nullable(T)), that's what we get, and the column metadata
			// should reflect the declared nullability, not the unwrapped form.
			Nullable: isNullableType(colType),
			Comment:  comment.String,
		}

		// ClickHouse doesn't have traditional primary keys in the SQL sense
		// The ORDER BY clause defines sort order, not uniqueness
		col.PrimaryKey = false

		cols = append(cols, col)
	}

	return cols, errw(rows.Err())
}

// tableTypeFromEngine returns the canonical table type (sqlz.TableTypeTable or
// sqlz.TableTypeView) based on the ClickHouse engine type. Views have engine
// "View" or "MaterializedView"; all other engines are considered tables.
func tableTypeFromEngine(engine string) string {
	switch engine {
	case "View", "MaterializedView":
		return sqlz.TableTypeView
	default:
		return sqlz.TableTypeTable
	}
}

// checkConstraintRe matches the start of a ClickHouse CONSTRAINT ... CHECK
// declaration inside a CREATE TABLE DDL string. The first capture group is
// the constraint name in one of three ClickHouse identifier forms:
//   - backtick-quoted:  `my ident`
//   - double-quoted:    "my ident"
//   - unquoted ASCII:   plain_name
//
// The match ends at the start of the CHECK expression; the caller scans
// forward from there to its end. The expression needn't start with a
// parenthesis: ClickHouse stores it as it formats it, so CHECK (price > 0)
// can read back as CHECK price > 0, and CHECK length(name) < 10 never had
// one.
var checkConstraintRe = regexp.MustCompile(
	"CONSTRAINT\\s+(`(?:[^`]|``)*`|\"(?:[^\"]|\"\")*\"|\\w+)\\s+CHECK\\b\\s*",
)

// unquoteCHIdent strips surrounding backtick or double-quote delimiters from a
// ClickHouse identifier captured by checkConstraintRe, unescaping any doubled
// inner quote (a doubled backtick becomes a single backtick; "" becomes ").
// Unquoted identifiers are returned as-is.
func unquoteCHIdent(s string) string {
	if len(s) >= 2 {
		switch {
		case s[0] == '`' && s[len(s)-1] == '`':
			return strings.ReplaceAll(s[1:len(s)-1], "``", "`")
		case s[0] == '"' && s[len(s)-1] == '"':
			return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
		}
	}
	return s
}

// getClickHouseCheckConstraints returns the CHECK constraints declared on
// ClickHouse tables in dbName. If tblName is non-empty, only constraints for
// that table are returned; passing an empty tblName returns all tables.
//
// ClickHouse has no dedicated catalog table for CHECK constraints; they are
// extracted by parsing system.tables.create_table_query with a bounded regex
// followed by a parenthesis-depth walk. Graceful: if none are found or parsing
// fails, an empty slice is returned without error.
func getClickHouseCheckConstraints(
	ctx context.Context, db sqlz.DB, dbName, tblName string,
) ([]*metadata.CheckConstraint, error) {
	log := lg.FromContext(ctx)

	query := "SELECT name, create_table_query FROM system.tables" +
		" WHERE database = ? AND engine NOT IN ('View', 'MaterializedView')"
	args := []any{dbName}
	if tblName != "" {
		query += ` AND name = ?`
		args = append(args, tblName)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	var checks []*metadata.CheckConstraint
	for rows.Next() {
		var name, createQuery string
		if err = rows.Scan(&name, &createQuery); err != nil {
			return nil, errw(err)
		}
		checks = append(checks, extractClickHouseCheckConstraints(createQuery, name)...)
	}
	return checks, errw(rows.Err())
}

// extractClickHouseCheckConstraints parses a ClickHouse CREATE TABLE DDL
// string and extracts any CONSTRAINT <name> CHECK <expr> declarations. The
// returned constraints have their Table field set to tblName.
//
// The extractor uses a two-step approach: a regexp locates each CONSTRAINT ...
// CHECK header and captures the constraint name, skipping a match that starts
// inside quotes, such as in a column comment; a quote-aware scan then finds
// the end of the expression, the first comma or closing parenthesis at the
// column list's own level, outside any bracket the expression opens. Parentheses that wrap the whole expression are
// dropped, so that CHECK (price > 0) and CHECK price > 0 both give
// "price > 0".
//
// Graceful: an expression with no end (malformed DDL) yields an empty clause;
// the constraint is still appended so the name is surfaced.
func extractClickHouseCheckConstraints(ddl, tblName string) []*metadata.CheckConstraint {
	matches := checkConstraintRe.FindAllStringSubmatchIndex(ddl, -1)
	if len(matches) == 0 {
		return nil
	}
	quoted := chQuotedMask(ddl)
	checks := make([]*metadata.CheckConstraint, 0, len(matches))
	for _, m := range matches {
		if quoted[m[0]] {
			// Text in a string literal, such as a column comment, that only
			// looks like a constraint.
			continue
		}
		// m[2]:m[3] is the name capture group (may be backtick/double-quoted).
		name := unquoteCHIdent(ddl[m[2]:m[3]])
		// m[1] is the byte position where the CHECK expression starts.
		var clause string
		if end := chExprEnd(ddl, m[1], true); end >= 0 {
			clause = unwrapParens(strings.TrimSpace(ddl[m[1]:end]))
		}
		checks = append(checks, &metadata.CheckConstraint{
			Table:  tblName,
			Name:   name,
			Clause: clause,
		})
	}
	return checks
}

// unwrapParens returns expr without the parentheses that wrap it whole, if
// any: "(a > 0)" gives "a > 0", but "(a >= 0) AND (a <= 9)" is returned as
// is, since its first parenthesis closes before its end.
func unwrapParens(expr string) string {
	if !strings.HasPrefix(expr, "(") {
		return expr
	}
	if inner := balancedParenContents(expr, 0); len(inner) == len(expr)-2 {
		return strings.TrimSpace(inner)
	}
	return expr
}

// balancedParenContents returns the text between the opening paren at position
// start and its matching closing paren, exclusive of both parens. Returns an
// empty string if start is out of range, ddl[start] != '(', or the parens are
// unbalanced. Quotes and brackets are handled as chExprEnd handles them.
func balancedParenContents(ddl string, start int) string {
	if start < 0 || start >= len(ddl) || ddl[start] != '(' {
		return ""
	}
	end := chExprEnd(ddl, start+1, false)
	if end < 0 || ddl[end] != ')' {
		return "" // unbalanced / malformed DDL
	}
	return ddl[start+1 : end]
}

// chExprEnd returns the position of the first closing bracket in ddl, from
// start, that isn't matched by an opening bracket after start, or, if
// stopAtComma is true, of the first comma outside any bracket opened after
// start, whichever comes first. Parentheses, square brackets (an array
// literal) and braces (a map literal) all count. It returns -1 if there's
// neither. Quotes are skipped as chScan skips them.
func chExprEnd(ddl string, start int, stopAtComma bool) int {
	end := -1
	depth := 0
	chScan(ddl, start, func(i int, ch byte) bool {
		switch ch {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				end = i
				return false
			}
			depth--
		case ',':
			if stopAtComma && depth == 0 {
				end = i
				return false
			}
		}
		return true
	})
	return end
}

// chQuotedMask returns, for each byte of ddl, whether it's inside quotes, as
// chScan determines them from the start of ddl. A quote character itself
// counts as inside.
func chQuotedMask(ddl string) []bool {
	quoted := make([]bool, len(ddl))
	for i := range quoted {
		quoted[i] = true
	}
	chScan(ddl, 0, func(i int, _ byte) bool {
		quoted[i] = false
		return true
	})
	return quoted
}

// chScan calls fn with each byte of ddl from start that's outside quotes,
// and its position, until fn returns false. It's string-literal- and
// identifier-quote-aware: single-quoted strings ('...'), backtick-quoted
// identifiers (`...`) and double-quoted identifiers ("..."), quote characters
// included, are skipped. Both SQL-standard doubled-quote escapes (”, “, "")
// and backslash-escaped characters are handled inside quotes.
func chScan(ddl string, start int, fn func(i int, ch byte) bool) {
	if start < 0 {
		return
	}
	var quote byte // the open quote character, or 0 outside quotes
	for i := start; i < len(ddl); i++ {
		ch := ddl[i]
		if quote != 0 {
			switch ch {
			case '\\':
				i++ // skip backslash-escaped char (e.g. \')
			case quote:
				// A doubled quote ('', ``, "") stays inside the quotes.
				if i+1 < len(ddl) && ddl[i+1] == quote {
					i++
				} else {
					quote = 0
				}
			}
			continue
		}
		if ch == '\'' || ch == '`' || ch == '"' {
			quote = ch
			continue
		}
		if !fn(i, ch) {
			return
		}
	}
}

// getClickHouseViewDefinitions returns a map of view name -> defining SELECT
// for views in dbName. ClickHouse exposes the SELECT text directly in
// system.tables.as_select; create_table_query is used as a fallback when
// as_select is empty.
//
// If tblName is non-empty, only that view is returned. Passing an empty
// tblName returns all views and materialized views.
func getClickHouseViewDefinitions(ctx context.Context, db sqlz.DB, dbName, tblName string) (map[string]string, error) {
	log := lg.FromContext(ctx)

	query := "SELECT name, as_select, create_table_query FROM system.tables" +
		" WHERE database = ? AND engine IN ('View', 'MaterializedView')"
	args := []any{dbName}
	if tblName != "" {
		query += ` AND name = ?`
		args = append(args, tblName)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(log, rows)

	defs := make(map[string]string)
	for rows.Next() {
		var name, asSelect, createQuery string
		if err = rows.Scan(&name, &asSelect, &createQuery); err != nil {
			return nil, errw(err)
		}
		def := asSelect
		if def == "" {
			// Fallback: extract the SELECT from the full CREATE VIEW DDL.
			def = extractViewSelectFromCHDDL(createQuery)
		}
		defs[name] = def
	}
	return defs, errw(rows.Err())
}

// reCHViewAsSelect matches the "AS SELECT" separator case-insensitively in a
// ClickHouse DDL string. The whitespace around AS is matched flexibly (one or
// more spaces, tabs, or newlines) so a DDL rendered with non-single-space
// separators is still recognized. The SELECT keyword is a capture group so
// callers slice from its start, keeping "SELECT ..." in the result. The regex
// operates on the original bytes, so the match index is a valid byte offset
// into the original string regardless of any non-ASCII characters before it.
var reCHViewAsSelect = regexp.MustCompile(`(?i)\sAS\s+(SELECT\b)`)

// reCHViewAs matches the first whitespace-delimited "AS" separator
// case-insensitively (whitespace-flexible, like reCHViewAsSelect). Used as a
// fallback when reCHViewAsSelect finds no match.
var reCHViewAs = regexp.MustCompile(`(?i)\sAS\s+`)

// extractViewSelectFromCHDDL extracts the SELECT portion from a ClickHouse
// CREATE [MATERIALIZED] VIEW DDL string. ClickHouse stores the full DDL in
// create_table_query as "CREATE [MATERIALIZED] VIEW db.name AS SELECT ...".
//
// The function first searches for the more-specific "AS SELECT" marker
// (case-insensitive) to avoid splitting on an "AS" that appears before the
// defining SELECT (e.g. a column alias or TO clause). It falls back to the
// first case-insensitive "AS" separator if "AS SELECT" is not found, which
// also handles views whose body opens with a WITH clause rather than SELECT.
//
// Whitespace around the AS separator is matched flexibly, so DDL rendered with
// multiple spaces, tabs, or newlines between AS and SELECT is still parsed.
//
// Returns "" if neither pattern is present; returning the raw DDL blob when
// no SELECT is found is unhelpful and incorrect.
//
// The match is performed with a regexp on the original ddl string rather than
// on strings.ToUpper(ddl), because strings.ToUpper can change the byte length
// of non-ASCII runes (e.g. the Unicode fi-ligature U+FB01 expands from 3 bytes to
// 2-byte "FI"), making an index from the uppercased copy invalid when applied
// to the original, a source of corrupted output or an out-of-range slice panic.
func extractViewSelectFromCHDDL(ddl string) string {
	// Prefer the specific "AS SELECT" pattern to avoid false splits on an
	// earlier "AS" (e.g. a column alias or a TO clause). loc[2] is the byte
	// offset of the SELECT capture group, so the result begins at "SELECT".
	if loc := reCHViewAsSelect.FindStringSubmatchIndex(ddl); loc != nil {
		return strings.TrimSpace(ddl[loc[2]:])
	}
	// Fallback: first "AS" separator (handles unusual formatting, a WITH-clause
	// body, or non-SELECT views). loc[1] is the byte offset just past the
	// matched separator, robust to however much whitespace it spanned.
	if loc := reCHViewAs.FindStringIndex(ddl); loc != nil {
		return strings.TrimSpace(ddl[loc[1]:])
	}
	// No recognizable AS separator: do not return the raw DDL blob.
	return ""
}

// Type prefix lengths for ClickHouse wrapper types.
const (
	// nullablePrefixLen is the length of the "Nullable(" prefix string.
	nullablePrefixLen = len("Nullable(")

	// lowCardinalityPrefixLen is the length of the "LowCardinality(" prefix string.
	lowCardinalityPrefixLen = len("LowCardinality(")
)

// isNullableType checks if a ClickHouse type string has Nullable as its
// outermost wrapper. It returns true for "Nullable(String)" but false for
// "LowCardinality(Nullable(String))" because the outer wrapper is LowCardinality.
//
// Use this function when reading from system.columns, where the type string
// reflects the declared schema type. In system.columns, a column declared as
// "Nullable(String)" will have exactly that type string, making direct prefix
// matching correct.
//
// For query result processing where the ClickHouse driver may report types like
// "LowCardinality(Nullable(String))", use isNullableTypeUnwrapped instead.
func isNullableType(typeName string) bool {
	return len(typeName) > nullablePrefixLen && typeName[:nullablePrefixLen] == "Nullable("
}

// isNullableTypeUnwrapped checks if a ClickHouse type is nullable after
// stripping any LowCardinality wrapper. It returns true for both "Nullable(T)"
// and "LowCardinality(Nullable(T))".
//
// ClickHouse's LowCardinality is a storage optimization that can wrap Nullable
// types. When processing query results via sql.ColumnType.DatabaseTypeName(),
// the driver reports the full type including LowCardinality. For example, a
// column declared as "LowCardinality(Nullable(String))" will be reported with
// that exact type string.
//
// The standard sql.ColumnType.Nullable() method may not correctly report
// nullability for ClickHouse types, so we must detect it from the type name.
// This function handles both patterns:
//   - "Nullable(String)" -> true
//   - "LowCardinality(Nullable(String))" -> true
//   - "LowCardinality(String)" -> false
//   - "String" -> false
//
// Use this function in recordMetaFromColumnTypes when processing query results.
// For schema metadata from system.columns, use isNullableType instead.
func isNullableTypeUnwrapped(typeName string) bool {
	// Strip LowCardinality wrapper if present.
	if len(typeName) > lowCardinalityPrefixLen+1 && typeName[:lowCardinalityPrefixLen] == "LowCardinality(" {
		typeName = typeName[lowCardinalityPrefixLen : len(typeName)-1]
	}

	return isNullableType(typeName)
}

// baseTypeFromClickHouseType strips wrapper types (LowCardinality, Nullable)
// from a ClickHouse type string and returns the unwrapped base type.
//
// Examples:
//   - "Nullable(UInt16)" -> "UInt16"
//   - "LowCardinality(Nullable(String))" -> "String"
//   - "LowCardinality(String)" -> "String"
//   - "String" -> "String"
func baseTypeFromClickHouseType(chType string) string {
	// Strip LowCardinality wrapper if present. Must be done first since
	// LowCardinality can wrap Nullable: LowCardinality(Nullable(String)).
	if len(chType) > lowCardinalityPrefixLen+1 && chType[:lowCardinalityPrefixLen] == "LowCardinality(" {
		chType = chType[lowCardinalityPrefixLen : len(chType)-1]
	}

	// Strip Nullable wrapper if present. After stripping LowCardinality above,
	// we can use isNullableType which checks for direct Nullable(...) prefix.
	if isNullableType(chType) {
		chType = chType[nullablePrefixLen : len(chType)-1]
	}

	return chType
}

// kindFromClickHouseType maps ClickHouse type names to sq kind.Kind values.
// It handles wrapped types like LowCardinality(T) and Nullable(T) by
// first calling [baseTypeFromClickHouseType] to strip those wrappers,
// then matching the resulting base type.
//
// Matching strategy:
//
// The function uses a two-tier approach. Bare type names (e.g. "DateTime",
// "Int64") are matched exactly via a switch statement for performance.
// Parameterized types that ClickHouse reports with parenthesized arguments
// are matched via [strings.HasPrefix] in the default branch. This is
// necessary because ClickHouse's system.columns table reports these types
// with their full parameterization, not as bare names:
//
//   - DateTime64(3), DateTime64(6,'UTC'), DateTime('Europe/Berlin')
//   - FixedString(10), FixedString(255)
//   - Decimal(18,4), Decimal128(10)
//   - Array(String), Array(Array(Int32))
//
// The prefix-based matching in the default branch is ordered so that
// "DateTime" is checked first (to catch DateTime64(N) and DateTime('tz')
// variants that didn't match the exact switch cases).
//
// Type mapping:
//
//	ClickHouse Type                  -> sq Kind
//	---------------------------------------------------
//	Int8, Int16, Int32, Int64        -> kind.Int
//	UInt8, UInt16, UInt32, UInt64    -> kind.Int
//	Float32, Float64                 -> kind.Float
//	String                           -> kind.Text
//	FixedString(N)                   -> kind.Text
//	Bool                             -> kind.Bool
//	Date, Date32                     -> kind.Date
//	DateTime, DateTime64             -> kind.Datetime
//	DateTime('tz'), DateTime64(N)    -> kind.Datetime
//	DateTime64(N,'tz')               -> kind.Datetime
//	UUID                             -> kind.UUID
//	Decimal(P,S)                     -> kind.Decimal
//	Array(T)                         -> kind.Text (serialized as CSV text)
//	Unknown types                    -> kind.Text (safe fallback)
//
// Wrappers are stripped before mapping:
//   - LowCardinality(Nullable(String)) -> "String" -> kind.Text
//   - Nullable(Int64) -> "Int64" -> kind.Int
func kindFromClickHouseType(chType string) kind.Kind {
	chType = baseTypeFromClickHouseType(chType)

	switch chType {
	case "UInt8", "UInt16", "UInt32", "UInt64":
		return kind.Int
	case "Int8", "Int16", "Int32", "Int64":
		return kind.Int
	case "Float32", "Float64":
		return kind.Float
	case "String":
		return kind.Text
	case "Bool":
		return kind.Bool
	case "Date", "Date32":
		return kind.Date
	case "DateTime", "DateTime64":
		return kind.Datetime
	case "UUID":
		return kind.UUID
	default:
		// Check for DateTime/DateTime64 with parameters, e.g.
		// DateTime('UTC'), DateTime64(3), DateTime64(6,'UTC').
		if strings.HasPrefix(chType, "DateTime") {
			return kind.Datetime
		}
		// Check for FixedString(N) types - ClickHouse returns "FixedString(10)" not "FixedString".
		if strings.HasPrefix(chType, "FixedString") {
			return kind.Text
		}
		// Check for Decimal types.
		if strings.HasPrefix(chType, "Decimal") {
			return kind.Decimal
		}
		// Check for Array types.
		if strings.HasPrefix(chType, "Array") {
			return kind.Text // Arrays serialized as text for now
		}
		// Default to text for unknown types.
		return kind.Text
	}
}

// recordMetaFromColumnTypes creates record metadata from SQL column types
// returned by a query. This metadata is used to properly scan and transform
// query results into sq records.
//
// For each column, it:
//  1. Gets the database type name from sql.ColumnType.DatabaseTypeName()
//  2. Maps the ClickHouse type to an sq kind using kindFromClickHouseType
//  3. Determines nullability using isNullableTypeUnwrapped (handles
//     LowCardinality(Nullable(T)) patterns)
//  4. Sets the appropriate scan type based on kind and nullability
//
// The function uses isNullableTypeUnwrapped rather than isNullableType because
// the ClickHouse driver reports full type strings like
// "LowCardinality(Nullable(String))" where Nullable is not the outermost
// wrapper. See isNullableTypeUnwrapped documentation for details.
func recordMetaFromColumnTypes(ctx context.Context, colTypes []*sql.ColumnType) (record.Meta, error) {
	sColTypeData := make([]*record.ColumnTypeData, len(colTypes))
	ogColNames := make([]string, len(colTypes))
	for i, colType := range colTypes {
		dbTypeName := colType.DatabaseTypeName()
		knd := kindFromClickHouseType(dbTypeName)
		colTypeData := record.NewColumnTypeData(colType, knd)

		// The ClickHouse driver's sql.ColumnType.Nullable() method may not correctly
		// report nullability, so we detect it from DatabaseTypeName(). We use
		// isNullableTypeUnwrapped (not isNullableType) because the driver reports
		// full type strings like "LowCardinality(Nullable(String))" where Nullable
		// is not the outermost wrapper. Without unwrapping, we'd incorrectly treat
		// such columns as non-nullable, causing scan errors when NULL values appear.
		if isNullableTypeUnwrapped(dbTypeName) {
			colTypeData.Nullable = true
			colTypeData.HasNullable = true
		}

		setScanType(colTypeData, knd, colTypeData.Nullable)

		// ClickHouse Array types need special handling. The driver returns slices
		// (e.g., []string for Array(String)), but we've mapped them to kind.Text.
		// Override the scan type to use any, which can accept slice values.
		// The getNewRecordFunc will convert these to strings.
		if strings.HasPrefix(dbTypeName, "Array") {
			colTypeData.ScanType = sqlz.RTypeAny
		}

		sColTypeData[i] = colTypeData

		ogColNames[i] = colTypeData.Name
	}

	ogColNames = resolveQualifiedColNames(ogColNames)

	mungedColNames, err := driver.MungeResultColNames(ctx, ogColNames)
	if err != nil {
		return nil, err
	}

	recMeta := make(record.Meta, len(colTypes))
	for i := range sColTypeData {
		recMeta[i] = record.NewFieldMeta(sColTypeData[i], mungedColNames[i])
	}

	return recMeta, nil
}

// resolveQualifiedColNames strips the table qualifier (everything up to the
// final dot) from a result-column name, but only when doing so resolves a
// collision with another column. For a duplicate-column JOIN, ClickHouse
// disambiguates the colliding columns by keeping their table qualifier (e.g.
// "film_actor.actor_id"), unlike most databases which return the bare name.
// Stripping the qualifier lets the downstream dedup mechanism
// (driver.MungeResultColNames) rename the duplicate consistently (e.g.
// "actor_id_1"), matching the other drivers.
//
// ClickHouse only ever qualifies a name to disambiguate a duplicate, so this
// mirrors that: a dotted name is collapsed to its trailing segment only when
// that segment also occurs as another column's name. Names whose dot is part of
// an alias or expression (e.g. "avg(.actor_id)", "a.b", ".lead") collide with
// nothing and are preserved verbatim. When two qualified columns collide on
// their trailing segment (e.g. "sales.amount" and "returns.amount"), both are
// reduced to the bare name and then deduped ("amount", "amount_1"); the
// distinguishing qualifiers are intentionally dropped to match the other
// drivers. See https://github.com/neilotoole/sq/issues/834.
//
// Comparison is case-insensitive to match MungeResultColNames, which detects
// duplicates with strings.EqualFold.
func resolveQualifiedColNames(names []string) []string {
	// trailing returns the segment after the final dot, or the whole name when
	// there's no dot. This is the bare column name a qualifier would reduce to.
	trailing := func(name string) string {
		if idx := strings.LastIndex(name, "."); idx != -1 {
			return name[idx+1:]
		}
		return name
	}

	// Count how many columns share each trailing segment, case-insensitively
	// (matching MungeResultColNames). A segment that occurs more than once marks
	// a collision that a qualifier would disambiguate.
	freq := make(map[string]int, len(names))
	for _, name := range names {
		freq[strings.ToLower(trailing(name))]++
	}

	out := make([]string, len(names))
	for i, name := range names {
		// bare != name iff name is qualified (contains a dot). Strip the
		// qualifier only when the bare name collides with another column.
		if bare := trailing(name); bare != name && freq[strings.ToLower(bare)] > 1 {
			out[i] = bare
		} else {
			out[i] = name
		}
	}

	return out
}

// getNewRecordFunc returns a NewRecordFunc that transforms scanned row data
// into sq records. The function uses the provided record.Meta to interpret
// the raw scanned values and convert them to the appropriate Go types.
//
// This is used by RecordMeta to provide the transformation function that
// processes each row returned by a query.
//
// Special handling for ClickHouse Array types: When a column is an Array type,
// its scan type is set to any (to accept []T values from the driver). This
// function converts those slice values to comma-separated string representation
// before passing them to NewRecordFromScanRow.
func getNewRecordFunc(rowMeta record.Meta) driver.NewRecordFunc {
	// nullableElem[i] is true if column i is an Array whose element type
	// mentions Nullable, such as Array(Nullable(Int128)) or
	// Array(SimpleAggregateFunction(any, Nullable(Int128))). Nullable element
	// types aren't supported (gh545). Most of them scan as a slice of
	// pointers, which convertArrayToString rejects, but a wide integer scans
	// as []*big.Int whether or not it's Nullable, so for []*big.Int the column
	// type decides. That way such a column fails on every row, not just on a
	// row that happens to hold a NULL. The match is a plain substring test, so
	// it can also hit a quoted enum label; that's why it applies only to
	// []*big.Int, which no enum scans as.
	nullableElem := make([]bool, len(rowMeta))
	for i, fm := range rowMeta {
		typ := fm.DatabaseTypeName()
		if strings.HasPrefix(typ, "Array(") {
			nullableElem[i] = strings.Contains(typ, "Nullable(")
		}
	}

	unsupported := func(i int, val any) error {
		// The driver can't read this element type yet (gh545). Comparing the
		// unconverted slice to the original value used to panic (gh1684).
		return errz.Errorf("column %q: unsupported type %s (scanned as %T)",
			rowMeta[i].Name(), rowMeta[i].DatabaseTypeName(), val)
	}

	return func(row []any) (record.Record, error) {
		// Convert slice values (from Array columns) to strings. Only Array
		// columns scan into *any (see recordMetaFromColumnTypes), so a value held
		// in *any is always an array.
		for i, val := range row {
			ptr, isAny := val.(*any)
			if !isAny || ptr == nil || *ptr == nil {
				continue
			}

			if _, wide := (*ptr).([]*big.Int); wide && nullableElem[i] {
				return nil, unsupported(i, *ptr)
			}

			s, ok := convertArrayToString(*ptr)
			if !ok {
				return nil, unsupported(i, *ptr)
			}
			*ptr = s
		}
		rec, skipped := driver.NewRecordFromScanRow(rowMeta, row, nil)
		if len(skipped) > 0 {
			return nil, errz.Errorf("expected zero skipped cols but have %d: %v", len(skipped), skipped)
		}
		return rec, nil
	}
}

// convertArrayToString converts slice values to a comma-separated string
// representation. It reports false if val is not a slice of a supported
// element type. This is used to handle ClickHouse Array types which are
// scanned as Go slices but need to be stored as text in sq's record system.
func convertArrayToString(val any) (string, bool) {
	switch v := val.(type) {
	case []string:
		return strings.Join(v, ","), true
	case []int:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.Itoa(n)
		}
		return strings.Join(parts, ","), true
	case []int8:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatInt(int64(n), 10)
		}
		return strings.Join(parts, ","), true
	case []int16:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatInt(int64(n), 10)
		}
		return strings.Join(parts, ","), true
	case []int32:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatInt(int64(n), 10)
		}
		return strings.Join(parts, ","), true
	case []int64:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatInt(n, 10)
		}
		return strings.Join(parts, ","), true
	case []uint:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatUint(uint64(n), 10)
		}
		return strings.Join(parts, ","), true
	case []uint8:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatUint(uint64(n), 10)
		}
		return strings.Join(parts, ","), true
	case []uint16:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatUint(uint64(n), 10)
		}
		return strings.Join(parts, ","), true
	case []uint32:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatUint(uint64(n), 10)
		}
		return strings.Join(parts, ","), true
	case []uint64:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatUint(n, 10)
		}
		return strings.Join(parts, ","), true
	case []float32:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatFloat(float64(n), 'f', -1, 32)
		}
		return strings.Join(parts, ","), true
	case []float64:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.FormatFloat(n, 'f', -1, 64)
		}
		return strings.Join(parts, ","), true
	case []bool:
		parts := make([]string, len(v))
		for i, b := range v {
			parts[i] = strconv.FormatBool(b)
		}
		return strings.Join(parts, ","), true
	case []*big.Int:
		// Int128, Int256, UInt128 and UInt256 elements. The driver also
		// scans Array(Nullable(Int128)) and the like as []*big.Int, with nil
		// for NULL. getNewRecordFunc rejects those columns by type; the nil
		// check is a fallback.
		parts := make([]string, len(v))
		for i, n := range v {
			if n == nil {
				return "", false
			}
			parts[i] = n.String()
		}
		return strings.Join(parts, ","), true
	default:
		return "", false
	}
}

// setScanType sets the appropriate Go reflect.Type for scanning a column's
// values. The scan type determines what Go type will be used to receive values
// from the database driver during row scanning.
//
// For nullable columns, it uses sql.Null* types (e.g., sql.NullString,
// sql.NullInt64) which can represent NULL values. For non-nullable columns,
// it uses the corresponding primitive types (string, int64, etc.).
//
// Scan type mapping:
//
//	Kind        | Nullable         | Non-Nullable
//	------------|------------------|-------------
//	Text        | sql.NullString   | string
//	Int         | sql.NullInt64    | int64
//	Float       | sql.NullFloat64  | float64
//	Bool        | sql.NullBool     | bool
//	Datetime    | sql.NullTime     | time.Time
//	Date        | sql.NullTime     | time.Time
//	Time        | sql.NullTime     | time.Time
//	Decimal     | NullDecimal      | string
//	Bytes       | []byte           | []byte
//	UUID        | sql.NullString   | string
func setScanType(colTypeData *record.ColumnTypeData, knd kind.Kind, nullable bool) {
	if nullable {
		// Use nullable scan types to properly handle NULL values
		switch knd {
		case kind.Unknown, kind.Null, kind.Text, kind.UUID:
			colTypeData.ScanType = sqlz.RTypeNullString
		case kind.Decimal:
			colTypeData.ScanType = sqlz.RTypeNullDecimal
		case kind.Int:
			colTypeData.ScanType = sqlz.RTypeNullInt64
		case kind.Float:
			colTypeData.ScanType = sqlz.RTypeNullFloat64
		case kind.Bool:
			colTypeData.ScanType = sqlz.RTypeNullBool
		case kind.Datetime, kind.Date, kind.Time:
			colTypeData.ScanType = sqlz.RTypeNullTime
		case kind.Bytes:
			colTypeData.ScanType = sqlz.RTypeBytes // []byte handles nil naturally
		}
		return
	}

	// Non-nullable columns use regular scan types
	switch knd {
	case kind.Unknown, kind.Null, kind.Text, kind.Decimal, kind.UUID:
		colTypeData.ScanType = sqlz.RTypeString
	case kind.Int:
		colTypeData.ScanType = sqlz.RTypeInt64
	case kind.Float:
		colTypeData.ScanType = sqlz.RTypeFloat64
	case kind.Bool:
		colTypeData.ScanType = sqlz.RTypeBool
	case kind.Datetime, kind.Date, kind.Time:
		colTypeData.ScanType = sqlz.RTypeTime
	case kind.Bytes:
		colTypeData.ScanType = sqlz.RTypeBytes
	}
}

// semverRx matches a leading dotted-numeric version token (up to three parts).
var semverRx = regexp.MustCompile(`^v?(\d+(?:\.\d+){0,2})`)

// parseSemver normalizes a ClickHouse version() string to canonical semver
// (e.g. "v25.3.2"). ClickHouse versions are four-part; the regex caps at three.
func parseSemver(raw string) (string, error) {
	m := semverRx.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return "", errz.Errorf("no semver in clickhouse version string: %q", raw)
	}
	v := semver.Canonical("v" + m[1])
	if !semver.IsValid(v) {
		return "", errz.Errorf("invalid clickhouse semver %q from %q", v, raw)
	}
	return v, nil
}

// DBSemver implements driver.SQLDriver.
func (d *driveri) DBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	var raw string
	if err := db.QueryRowContext(ctx, "SELECT version()").Scan(&raw); err != nil {
		return "", errw(err)
	}
	return parseSemver(raw)
}
