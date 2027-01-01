package bqfixture

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"path"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// sakilaFS holds Sakila: SQL for the schema, and a file of rows for each table,
// as gzipped newline-delimited JSON.
//
//go:embed sakila/*.sql sakila/data/*.ndjson.gz
var sakilaFS embed.FS

// sakilaFiles is the content of sakilaFS.
type sakilaFiles struct {
	// data has each table's gzipped rows, by table name.
	data map[string][]byte

	// hash identifies the content of all the files.
	hash string

	// tables, constraints and views have the statements of the SQL files.
	tables, constraints, views []string
}

// loadSakila returns the content of sakilaFS.
func loadSakila() (*sakilaFiles, error) {
	sak := &sakilaFiles{data: map[string][]byte{}}
	hash := sha256.New()
	// WalkDir goes in lexical order, so the hash is stable.
	err := fs.WalkDir(sakilaFS, "sakila", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := sakilaFS.ReadFile(name)
		if err != nil {
			return err
		}
		_, _ = hash.Write([]byte(name + "\x00"))
		_, _ = hash.Write(b)

		switch base := path.Base(name); base {
		case "tables.sql":
			sak.tables = splitSQL(string(b))
		case "constraints.sql":
			sak.constraints = splitSQL(string(b))
		case "views.sql":
			sak.views = splitSQL(string(b))
		default:
			sak.data[strings.TrimSuffix(base, ".ndjson.gz")] = b
		}
		return nil
	})
	if err != nil {
		return nil, errz.Err(err)
	}
	sak.hash = hex.EncodeToString(hash.Sum(nil))[:8]
	return sak, nil
}

// splitSQL returns the statements in the content of a generated SQL file. That
// has a comment only at its start, and a semicolon at the end of a line only
// after a statement.
func splitSQL(src string) []string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	_, src, _ = strings.Cut(src, "\n\n")
	var stmts []string
	for stmt := range strings.SplitSeq(src, ";\n") {
		if stmt = strings.TrimSpace(stmt); stmt != "" {
			stmts = append(stmts, stmt)
		}
	}
	return stmts
}
