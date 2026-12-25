// Package sl3shared holds code shared by the drivers whose databases are
// SQLite underneath: the sqlite3 driver, and the rqlite driver, whose server
// runs SQLite. Unlike package sqlparser, which only parses SQL text, code
// here may read the database.
package sl3shared
