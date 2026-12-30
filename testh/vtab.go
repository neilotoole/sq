package testh

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// Declarations of the unreadable tables in the database that
// [UnreadableVTabSource] creates, and the errors that SQLite returns for them.
const (
	// VTabNoModuleDDL declares table "no_module", whose module doesn't exist.
	VTabNoModuleDDL = `CREATE VIRTUAL TABLE no_module USING sq_missing(a, b)`
	// VTabNoModuleErr is SQLite's error for table "no_module".
	VTabNoModuleErr = `no such module: sq_missing`

	// VTabNoTokenizerDDL declares table "no_tokenizer". It uses the ICU
	// tokenizer, which needs a build tag (sqlite_icu) that sq doesn't set.
	VTabNoTokenizerDDL = `CREATE VIRTUAL TABLE no_tokenizer USING fts4(body, tokenize=icu)`
	// VTabNoTokenizerErr is SQLite's error for table "no_tokenizer".
	VTabNoTokenizerErr = `unknown tokenizer: icu`
)

// UnreadableVTabSource returns a source for a new SQLite database that has two
// virtual tables that sq can't open, "no_module" and "no_tokenizer", and an
// ordinary table, "plain", with two rows. In a listing, "plain" sorts after the
// other two. The source isn't added to a collection.
func UnreadableVTabSource(tb testing.TB, handle string) *source.Source {
	tb.Helper()

	fp := tu.TempFile(tb, "unreadable_vtab.db")
	db, err := sql.Open("sqlite3", fp)
	require.NoError(tb, err)
	defer func() { require.NoError(tb, db.Close()) }()

	// SQLite refuses to create these tables, so write them directly to the
	// schema, as if another tool that has the modules had created them.
	_, err = db.ExecContext(tb.Context(), `CREATE TABLE plain (id INTEGER PRIMARY KEY);
INSERT INTO plain VALUES (1), (2);
PRAGMA writable_schema = ON;
INSERT INTO sqlite_master (type, name, tbl_name, rootpage, sql) VALUES
  ('table', 'no_module', 'no_module', 0, '`+VTabNoModuleDDL+`'),
  ('table', 'no_tokenizer', 'no_tokenizer', 0, '`+VTabNoTokenizerDDL+`');
PRAGMA writable_schema = OFF;`)
	require.NoError(tb, err)

	return &source.Source{
		Handle:   handle,
		Location: location.Parse(drivertype.SQLite, sqlite3.Prefix+fp),
	}
}
