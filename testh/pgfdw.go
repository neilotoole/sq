package testh

import "github.com/neilotoole/sq/libsq/source"

// CreateFileFDW creates Postgres's file_fdw extension in the database of src, a
// Postgres source, if it doesn't exist. A test can then create a foreign table
// that reads a file on the server, or that can't be read, because there's no
// such file. A database can have an extension only once, so tests share it, and
// it isn't dropped.
//
// IF NOT EXISTS doesn't prevent an error if two sessions create an extension at
// once, so this takes a lock on the server, which also works for tests of
// different packages.
func (h *Helper) CreateFileFDW(src *source.Source) {
	h.T.Helper()
	h.ExecSQL(src, `DO $$ BEGIN
PERFORM pg_advisory_xact_lock(hashtext('sq_test_file_fdw'));
CREATE EXTENSION IF NOT EXISTS file_fdw SCHEMA public;
END $$`)
}
