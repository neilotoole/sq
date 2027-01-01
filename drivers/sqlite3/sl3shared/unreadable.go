package sl3shared

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// This file has the parts that the drivers share for listing virtual tables and
// views that SQLite can't read, with the reason, instead of failing inspection
// of the whole source. Each driver recognizes the errors itself, because they
// have different types.
// See: https://github.com/neilotoole/sq/issues/2482

// IsVTabClause is a SQL condition that's true for a sqlite_master row that
// describes a virtual table. SQLite normalizes the start of the stored
// statement, so the match is exact.
const IsVTabClause = `type = 'table' AND substr("sql", 0, 21) == 'CREATE VIRTUAL TABLE'`

// IsUnreadableCandidateClause is a SQL condition that's true for the
// sqlite_master row of a virtual table or view. Those are the tables that can
// fail to be read while the rest of the database is fine: a virtual table's
// module may be unavailable, or its data damaged, and a view's query may use
// something that's missing.
const IsUnreadableCandidateClause = `(type = 'view' OR (` + IsVTabClause + `))`

// FKTargetColExpr is the target column of a pragma_foreign_key_list row aliased
// as fkl. A foreign key declared without target columns, such as "REFERENCES
// parent", targets the parent's primary key, and SQLite reports "to" as NULL.
// The expression then looks up the primary key column at the same key position:
// fkl.seq counts from 0, and pk from 1. It yields an empty string if there's no
// such column, for example because the parent table doesn't exist.
//
// A parent that's a virtual table or view is skipped, and so also yields an empty
// string: pragma_table_info opens the table, and if SQLite can't open it, the
// whole query fails (gh1693).
const FKTargetColExpr = `COALESCE(fkl."to",
  (SELECT ti.name FROM pragma_table_info((
    SELECT name FROM sqlite_master
    WHERE name = fkl."table" COLLATE NOCASE AND type = 'table' AND NOT (` + IsVTabClause + `)
  )) AS ti WHERE ti.pk = fkl.seq + 1),
  '')`

// MaybeFKParentExpr is a SQL expression that's 0 if no foreign key references the
// table whose name is its one parameter, a value from [FKParentParam]. If it's 1,
// there could be one: it only looks for the name in the SQL of the tables that have
// foreign keys.
//
// It's for a view or virtual table. SQLite lets a foreign key reference one, even
// though it can't enforce it, but that's rare. With this expression in a query that's
// needed anyway, there's no need for another query of each view, which makes
// "sq diff" noticeably slower for a source with many of them.
const MaybeFKParentExpr = `EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table'
 AND instr(lower("sql"), 'references') > 0 AND instr(lower("sql"), lower(?)) > 0)`

// FKParentParam returns the parameter of [MaybeFKParentExpr] for tblName. If the name
// has a quote character, which SQL can escape in more than one way, it returns an
// empty string, which matches any SQL.
func FKParentParam(tblName string) string {
	if strings.ContainsAny(tblName, "\"'`") {
		return ""
	}
	return tblName
}

// NewUnreadableTable returns metadata for a virtual table or view that can't be
// read. Arg dbType is its sqlite_master type, ddl its declaration, and reason
// SQLite's error message. As [metadata.Table.Error] documents, the metadata has
// no columns, even if they're known because it's reading the rows that fails.
func NewUnreadableTable(name, fqName, dbType, ddl, reason string) *metadata.Table {
	tblMeta := &metadata.Table{
		Name:        name,
		FQName:      fqName,
		TableType:   sqlz.TableTypeVirtual,
		DBTableType: dbType,
		Error:       reason,
		Definition:  ddl,
		RowCount:    -1, // Unknown.
	}
	if dbType == sqlz.TableTypeView {
		tblMeta.TableType = sqlz.TableTypeView
		tblMeta.ViewDefinition = ddl
	}
	return tblMeta
}

// TableNamesJSON returns the names of tbls as a JSON array, for use as the
// argument of SQLite's json_each function.
func TableNamesJSON(tbls []*metadata.Table) (string, error) {
	names := make([]string, len(tbls))
	for i := range tbls {
		names[i] = tbls[i].Name
	}
	b, err := json.Marshal(names)
	if err != nil {
		return "", errz.Err(err)
	}
	return string(b), nil
}

// OmitDroppedUnreadable returns tblMetas without any unreadable table that no
// longer exists. If a virtual table or view is dropped during the scan, reading
// it fails with "no such table", but so does reading one that uses a missing
// table. The name in the error doesn't tell them apart: for a view declared as
// "CREATE VIEW v AS SELECT v.* FROM t", SQLite says that there's no such table as
// v. The table may also have been dropped after it was found to be unreadable.
func OmitDroppedUnreadable(ctx context.Context, db sqlz.DB, tblMetas []*metadata.Table, errw func(error) error,
) ([]*metadata.Table, error) {
	isUnreadable := func(tblMeta *metadata.Table) bool { return tblMeta.Error != "" }
	if !slices.ContainsFunc(tblMetas, isUnreadable) {
		return tblMetas, nil
	}

	rows, err := db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type IN ('table', 'view')`)
	if err != nil {
		return nil, errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)
	exists := map[string]bool{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, errw(err)
		}
		exists[name] = true
	}
	if err = rows.Err(); err != nil {
		return nil, errw(err)
	}

	return slices.DeleteFunc(tblMetas, func(tblMeta *metadata.Table) bool {
		if !isUnreadable(tblMeta) || exists[tblMeta.Name] {
			return false
		}
		LogVanished(ctx, tblMeta.Name)
		return true
	}), nil
}

// LogVanished logs that tblName is left out of the metadata of its source,
// because it was dropped during the scan.
func LogVanished(ctx context.Context, tblName string) {
	lg.FromContext(ctx).Warn("Table vanished during metadata scan; omitting", lga.Table, tblName)
}
