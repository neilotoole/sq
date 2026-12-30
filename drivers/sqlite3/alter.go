package sqlite3

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/neilotoole/sq/drivers/sqlite3/pragma"
	"github.com/neilotoole/sq/drivers/sqlite3/sl3shared"
	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// AlterTableRename implements driver.SQLDriver.
func (d *driveri) AlterTableRename(ctx context.Context, db sqlz.DB, tbl, newName string) error {
	q := fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`, d.tblfmt(tbl), stringz.DoubleQuote(newName))
	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename table {%s} to {%s}", tbl, newName)
}

// AlterTableRenameColumn implements driver.SQLDriver.
func (d *driveri) AlterTableRenameColumn(ctx context.Context, db sqlz.DB, tbl, col, newName string) error {
	q := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s",
		d.tblfmt(tbl), stringz.DoubleQuote(col), stringz.DoubleQuote(newName))
	_, err := db.ExecContext(ctx, q)
	return errz.Wrapf(errw(err), "alter table: failed to rename column {%s.%s} to {%s}", tbl, col, newName)
}

// AlterTableAddColumn implements driver.SQLDriver.
func (d *driveri) AlterTableAddColumn(ctx context.Context, db sqlz.DB, tbl, col string, knd kind.Kind) error {
	q := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s ",
		d.tblfmt(tbl), stringz.DoubleQuote(col)) + DBTypeForKind(knd)
	if knd == kind.UUID {
		q += " COLLATE NOCASE"
	}

	_, err := db.ExecContext(ctx, q)
	if err != nil {
		return errz.Wrapf(errw(err), "alter table: failed to add column {%s} to table {%s}", col, tbl)
	}

	return nil
}

// AlterTableColumnKinds implements driver.SQLDriver. Note that SQLite doesn't
// really support altering column types, so this is a hacky implementation.
// It's not guaranteed that indices, constraints, etc. will be preserved. See:
//
//   - https://www.sqlite.org/lang_altertable.html
//   - https://www.sqlite.org/faq.html#q11
//   - https://www.sqlitetutorial.net/sqlite-alter-table/
//
// AUTOINCREMENT sequence continuity is preserved across the rebuild (gh757):
// the table's sqlite_sequence row is captured before the rebuild and restored
// afterward, so the next insert picks seq+1 rather than MAX(rowid)+1.
//
// Note that colNames and kinds must be the same length.
func (d *driveri) AlterTableColumnKinds(ctx context.Context, db sqlz.DB,
	tblName string, colNames []string, kinds []kind.Kind,
) (err error) {
	if len(colNames) != len(kinds) {
		return errz.New("sqlite3: alter table: mismatched count of columns and kinds")
	}

	// It's recommended to disable foreign keys before this alter procedure.
	if restorePragmaFK, fkErr := pragmaDisableForeignKeys(ctx, db); fkErr != nil {
		return fkErr
	} else if restorePragmaFK != nil {
		defer restorePragmaFK()
	}

	// Use the table's stored name from here on, so that the rebuilt table
	// keeps it, and its sqlite_sequence row is found (gh1311).
	q := "SELECT name, sql FROM " + sl3shared.MasterTable(d.schema) +
		" WHERE type='table' AND name = ? COLLATE NOCASE"
	var ogDDL string
	if err = sqlz.ScanRow(ctx, db, q, []any{tblName}, &tblName, &ogDDL); err != nil {
		return errz.Wrapf(err, "sqlite3: alter table: failed to read original DDL")
	}

	// Capture the table's sqlite_sequence row (if any) before the rebuild.
	// The DROP TABLE below removes the row, so without a restore the next
	// AUTOINCREMENT insert would pick MAX(rowid)+1 rather than seq+1,
	// silently reusing rowids of previously deleted rows (gh757).
	srcSeq, err := readSqliteSequence(ctx, db, d.schema, tblName)
	if err != nil {
		return err
	}

	allColDefs, err := sqlparser.ExtractCreateTableStmtColDefs(ogDDL)
	if err != nil {
		return errz.Wrapf(err, "sqlite3: alter table: failed to extract column definitions from DDL")
	}

	var colDefs []*sqlparser.ColDef
	for i, colName := range colNames {
		for _, cd := range allColDefs {
			if cd.Name == colName {
				colDefs = append(colDefs, cd)
				break
			}
		}
		if len(colDefs) != i+1 {
			return errz.Errorf("sqlite3: alter table: column {%s} not found in table DDL", colName)
		}
	}

	// Locate the table identifier in the original DDL so its byte offset
	// is known. Avoids unanchored strings.Replace, which can misfire when
	// the table name also appears as a column-name prefix or inside a
	// comment / default literal.
	tblIdent, err := sqlparser.ExtractTableIdentFromCreateTableStmt(ogDDL)
	if err != nil {
		return errz.Wrap(err, "sqlite3: alter table: failed to extract table identifier from DDL")
	}

	nuTblName := "tmp_tbl_alter_" + stringz.Uniq32()
	edits := make([]sqlparser.Edit, 0, len(colDefs)+1)
	for i, colDef := range colDefs {
		// Each of colNames has one colDef, and len(colNames) == len(kinds).
		knd := kinds[i] //nolint:gosec // G602 false positive: i < len(colDefs) == len(kinds)
		edits = append(edits, alterColTypeEdits(ctx, ogDDL, colDef, knd)...)
	}
	// The stored DDL doesn't name the schema, so give the temporary table the
	// schema of the original.
	edits = append(edits, sqlparser.Edit{
		Start:       tblIdent.TableOffset,
		End:         tblIdent.TableOffset + len(tblIdent.RawTable),
		Replacement: d.tblfmt(nuTblName),
	})

	nuDDL, err := sqlparser.ApplyEdits(ogDDL, edits)
	if err != nil {
		return errz.Wrap(err, "sqlite3: alter table: failed to apply DDL rewrites")
	}

	if _, err = db.ExecContext(ctx, nuDDL); err != nil {
		return errz.Wrapf(err, "sqlite3: alter table: failed to create temporary table")
	}

	projection, err := d.alterProjection(ctx, db, tblName, colDefs, kinds)
	if err != nil {
		return err
	}
	copyStmt := fmt.Sprintf(
		"INSERT INTO %s SELECT %s FROM %s",
		d.tblfmt(nuTblName), projection,
		d.tblfmt(tblName),
	)
	if _, err = db.ExecContext(ctx, copyStmt); err != nil {
		return errz.Wrapf(err, "sqlite3: alter table: failed to copy data to temporary table")
	}

	// Drop old table
	if _, err = db.ExecContext(ctx, "DROP TABLE "+d.tblfmt(tblName)); err != nil {
		return errz.Wrapf(err, "sqlite3: alter table: failed to drop original table")
	}

	// Rename new table to old table name
	if _, err = db.ExecContext(ctx, fmt.Sprintf(
		"ALTER TABLE %s RENAME TO %s",
		d.tblfmt(nuTblName),
		stringz.DoubleQuote(tblName),
	)); err != nil {
		return errz.Wrapf(err, "sqlite3: alter table: failed to rename temporary table")
	}

	if srcSeq.Valid {
		seqTbl := sl3shared.SequenceTable(d.schema)
		// Restore AUTOINCREMENT continuity (gh757). At this point the
		// rebuilt table's sqlite_sequence row, created by the copy and
		// renamed along with the table, holds MAX(rowid) of the copied
		// rows (0 if the copy moved no rows) rather than the original
		// seq. The UPDATE takes max(seq, captured) so the restore never
		// lowers the value already in place, and the conditional INSERT
		// covers the case of no row existing. Neither statement destroys
		// state, so a failure here can't lose the live sequence value.
		// sqlite_sequence has no unique constraint on name, which rules
		// out INSERT OR REPLACE.
		if _, err = db.ExecContext(ctx,
			"UPDATE "+seqTbl+" SET seq = max(seq, ?) WHERE name = ?",
			srcSeq.Int64, tblName); err != nil {
			return errz.Wrapf(errw(err),
				"sqlite3: alter table: table {%s} was rebuilt, but updating sqlite_sequence to %d failed",
				tblName, srcSeq.Int64)
		}
		if _, err = db.ExecContext(ctx,
			"INSERT INTO "+seqTbl+" (name, seq) SELECT ?, ? "+
				"WHERE NOT EXISTS (SELECT 1 FROM "+seqTbl+" WHERE name = ?)",
			tblName, srcSeq.Int64, tblName); err != nil {
			return errz.Wrapf(errw(err),
				"sqlite3: alter table: table {%s} was rebuilt, but restoring sqlite_sequence to %d failed",
				tblName, srcSeq.Int64)
		}
	}

	return nil
}

// alterProjection formats REAL values with the same shortest decimal
// representation used during ingest. SQLite's printf can round a 17-digit
// decimal to its neighbor even when both parse to the same REAL (gh1517).
func (d *driveri) alterProjection(ctx context.Context, db sqlz.DB, tbl string,
	cols []*sqlparser.ColDef, kinds []kind.Kind,
) (string, error) {
	toText := make(map[string]bool)
	for i, col := range cols {
		if kinds[i] == kind.Text && (strings.EqualFold(col.Type, "REAL") || strings.EqualFold(col.Type, "NUMERIC")) {
			toText[col.Name] = true
		}
	}
	if len(toText) == 0 {
		return "*", nil
	}

	// The DDL parser omits columns without a declared type.
	all, err := d.TableColumnTypes(ctx, db, tbl, nil)
	if err != nil {
		return "", err
	}
	exprs := make([]string, len(all))
	for i, col := range all {
		name := stringz.DoubleQuote(col.Name())
		exprs[i] = name
		if toText[col.Name()] {
			exprs[i] = fmt.Sprintf(`CASE WHEN typeof(%[1]s) = 'real' THEN sq_format_float(%[1]s) ELSE %[1]s END`, name)
		}
	}
	return strings.Join(exprs, ", "), nil
}

// alterColTypeEdits returns the edits that change the type of colDef to
// knd, in the DDL rewrite done by AlterTableColumnKinds. The type token is
// replaced, and the rest of the column definition is kept, with one
// exception for each direction of a change to or from UUID.
//
// A column changed to UUID is declared "UUID TEXT COLLATE NOCASE", as it
// would be from CREATE TABLE, and any COLLATE constraint the column already
// has is removed. SQLite uses the last COLLATE constraint of a column, so a
// kept "COLLATE BINARY" would make the UUID column case-sensitive.
//
// A UUID column changed to another kind loses its "COLLATE NOCASE", so that
// it is declared as it would be from CREATE TABLE, and compares
// case-sensitively like any other text column. Any other COLLATE constraint
// the column has is kept.
func alterColTypeEdits(ctx context.Context, ddl string, colDef *sqlparser.ColDef, knd kind.Kind) []sqlparser.Edit {
	if knd == kind.UUID {
		return sqlparser.ColTypeEdits(ddl, colDef, DBTypeForKind(knd), "NOCASE")
	}

	edits := sqlparser.ColTypeEdits(ddl, colDef, DBTypeForKind(knd), "")
	if kindFromDBTypeName(ctx, colDef.Name, colDef.RawType, nil) == kind.UUID {
		edits = append(edits, sqlparser.CollateRemovalEdits(ddl, colDef, "NOCASE")...)
	}
	return edits
}

// readSqliteSequence returns the sqlite_sequence row for tbl in schma, which may
// be empty. The result is invalid (and err nil) if the sqlite_sequence table
// doesn't exist, or has no row for tbl.
func readSqliteSequence(ctx context.Context, db sqlz.DB, schma, tbl string) (sql.NullInt64, error) {
	var seq sql.NullInt64

	// sqlite_sequence only exists once an AUTOINCREMENT table has been
	// created in the DB; querying it blindly would error.
	var n int
	if err := sqlz.ScanRow(
		ctx, db,
		"SELECT COUNT(*) FROM "+sl3shared.MasterTable(schma)+" WHERE type='table' AND name='sqlite_sequence'",
		nil, &n,
	); err != nil {
		return seq, errz.Wrap(errw(err),
			"sqlite3: alter table: failed to check for sqlite_sequence table")
	}
	if n == 0 {
		return seq, nil
	}

	if err := sqlz.ScanRow(
		ctx, db,
		"SELECT seq FROM "+sl3shared.SequenceTable(schma)+" WHERE name=?",
		[]any{tbl}, &seq,
	); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return seq, errz.Wrapf(errw(err),
			"sqlite3: alter table: failed to read sqlite_sequence for {%s}", tbl)
	}

	return seq, nil
}

// pragmaDisableForeignKeys disables foreign keys, returning a function that
// restores the original state of the foreign_keys pragma. If an error occurs,
// the returned restore function will be nil.
//
// Caveat: "PRAGMA foreign_keys" is a no-op inside an open transaction. SQLite
// silently ignores both the disable and the restore (no error is returned), so
// a caller that runs this within a transaction does NOT actually disable
// enforcement. Callers that depend on foreign keys really being off must invoke
// this in autocommit context. This is currently safe for the JSON/JSONL ingest
// path (gh866), whose cache tables have no foreign keys, but it is a trap for
// any future caller of AlterTableColumnKinds inside a transaction.
func pragmaDisableForeignKeys(ctx context.Context, db sqlz.DB) (restore func(), err error) {
	pragmaFkExisting, found, err := pragma.Read(ctx, db, "foreign_keys", errw)
	if err != nil {
		return nil, errz.Wrapf(err, "sqlite3: alter table: failed to read foreign_keys pragma")
	}
	if !found {
		return nil, errz.New("sqlite3: alter table: foreign_keys pragma returned no value")
	}

	if _, err = db.ExecContext(ctx, "PRAGMA foreign_keys=off"); err != nil {
		return nil, errz.Wrapf(err, "sqlite3: alter table: failed to disable foreign_keys pragma")
	}

	return func() {
		_, restoreErr := db.ExecContext(ctx, fmt.Sprintf("PRAGMA foreign_keys=%v", pragmaFkExisting))
		if restoreErr != nil {
			lg.FromContext(ctx).Error("sqlite3: alter table: failed to restore foreign_keys pragma", lga.Err, restoreErr)
		}
	}, nil
}
