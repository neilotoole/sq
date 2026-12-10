package dbxfixture

import (
	"embed"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// sakilaFS holds the Databricks Sakila SQL files.
//
//go:embed sakila/*.sql
var sakilaFS embed.FS

// The Sakila SQL files, one per build stage.
const (
	fileTables      = "sakila/databricks-sakila-tables.sql"
	fileData        = "sakila/databricks-sakila-data.sql"
	fileConstraints = "sakila/databricks-sakila-constraints.sql"
	fileViews       = "sakila/databricks-sakila-views.sql"
)

// sakilaFiles lists the Sakila SQL files.
var sakilaFiles = []string{fileTables, fileData, fileConstraints, fileViews}

// stmt is one SQL statement from a Sakila file.
type stmt struct {
	// File is the statement's file.
	File string

	// SQL is the statement text, without its terminating semicolon.
	SQL string

	// Ordinal is the statement's 1-based position in File.
	Ordinal int
}

// String returns the statement's file and ordinal, not its text, which can
// be hundreds of kilobytes.
func (s stmt) String() string {
	return s.File + " statement " + strconv.Itoa(s.Ordinal)
}

// splitStatements splits src into statements on semicolons outside
// single-quoted strings. Inside a string, a backslash escapes the next
// character (any character), and a doubled quote is a literal quote. Lines
// starting with "--" are dropped, as are blank statements.
func splitStatements(file, src string) []stmt {
	var (
		stmts   []stmt
		sb      strings.Builder
		inQuote bool
	)
	flush := func() {
		if s := strings.TrimSpace(sb.String()); s != "" {
			stmts = append(stmts, stmt{File: file, SQL: s, Ordinal: len(stmts) + 1})
		}
		sb.Reset()
	}

	lines := strings.SplitAfter(src, "\n")
	for _, line := range lines {
		if !inQuote && strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		for i := 0; i < len(line); i++ {
			ch := line[i]
			switch {
			case inQuote && ch == '\\' && i+1 < len(line):
				sb.WriteByte(ch)
				i++
				sb.WriteByte(line[i])
				continue
			case ch == '\'':
				inQuote = !inQuote
			case !inQuote && ch == ';':
				flush()
				continue
			}
			sb.WriteByte(ch)
		}
	}
	flush()
	return stmts
}

// alterTableRe captures the table of an ALTER TABLE statement.
var alterTableRe = regexp.MustCompile(`(?i)^ALTER\s+TABLE\s+(\w+)\s`)

// stages holds the Sakila SQL files' statements, by build stage.
type stages struct {
	// constraints holds the constraint statements grouped by table, in file
	// order.
	constraints map[string][]stmt

	// expectedRows holds each table's row count, as recorded in the data
	// file's header. It is empty for the placeholder data file.
	expectedRows map[string]int

	tables []stmt
	data   []stmt
	views  []stmt
}

// loadStages loads the Sakila SQL files, parsing them once per process.
// The result must not be modified.
var loadStages = sync.OnceValues(parseStages)

// parseStages parses the Sakila SQL files.
func parseStages() (*stages, error) {
	read := func(file string) ([]stmt, string, error) {
		b, err := sakilaFS.ReadFile(file)
		if err != nil {
			return nil, "", errz.Wrapf(err, "read {%s}", file)
		}
		return splitStatements(file, string(b)), string(b), nil
	}

	st := &stages{constraints: map[string][]stmt{}}
	var (
		dataSrc string
		cons    []stmt
		err     error
	)
	if st.tables, _, err = read(fileTables); err != nil {
		return nil, err
	}
	if st.data, dataSrc, err = read(fileData); err != nil {
		return nil, err
	}
	if st.expectedRows, err = parseRowCounts(dataSrc); err != nil {
		return nil, err
	}
	if cons, _, err = read(fileConstraints); err != nil {
		return nil, err
	}
	for _, s := range cons {
		m := alterTableRe.FindStringSubmatch(s.SQL)
		if m == nil {
			return nil, errz.Errorf("%s: not an ALTER TABLE statement", s)
		}
		st.constraints[m[1]] = append(st.constraints[m[1]], s)
	}
	if st.views, _, err = read(fileViews); err != nil {
		return nil, err
	}
	return st, nil
}

// rowCountsPrefix starts the data file header line that records each
// table's row count, for example "-- rows: actor=200 address=603".
const rowCountsPrefix = "-- rows:"

// parseRowCounts parses the row counts line of the data file. A file with
// no such line (the placeholder) gives an empty map.
func parseRowCounts(src string) (map[string]int, error) {
	counts := map[string]int{}
	for line := range strings.SplitSeq(src, "\n") {
		rest, ok := strings.CutPrefix(line, rowCountsPrefix)
		if !ok {
			continue
		}
		for field := range strings.FieldsSeq(rest) {
			tbl, n, ok := strings.Cut(field, "=")
			count, err := strconv.Atoi(n)
			if !ok || tbl == "" || err != nil {
				return nil, errz.Errorf("%s: invalid row count {%s}", fileData, field)
			}
			counts[tbl] = count
		}
		break
	}
	return counts, nil
}

// sakilaHash returns the fixture hash: fixtureVersion and the four Sakila
// SQL files.
func sakilaHash() (string, error) {
	return sqlHash(fixtureVersion, sakilaFS, sakilaFiles)
}

// Column is a column of a Sakila table, as defined by the tables file.
type Column struct {
	// Name is the column name.
	Name string

	// Type is the Databricks type, as written in the tables file, for
	// example "VARCHAR(45)" or "ARRAY<STRING>".
	Type string

	// Nullable is false if the column is NOT NULL.
	Nullable bool
}

var (
	createTableRe = regexp.MustCompile(`(?is)^CREATE\s+TABLE\s+(\w+)\s*\((.*)\)$`)
	columnRe      = regexp.MustCompile(`^(\w+)\s+(.+?)(\s+NOT\s+NULL)?$`)
)

// TableColumns returns the columns of each Sakila table, in order, parsed
// from the tables file.
func TableColumns() (map[string][]Column, error) {
	b, err := sakilaFS.ReadFile(fileTables)
	if err != nil {
		return nil, errz.Wrapf(err, "read {%s}", fileTables)
	}

	tables := map[string][]Column{}
	for _, s := range splitStatements(fileTables, string(b)) {
		m := createTableRe.FindStringSubmatch(s.SQL)
		if m == nil {
			return nil, errz.Errorf("%s: not a CREATE TABLE statement", s)
		}
		var cols []Column
		for line := range strings.SplitSeq(m[2], "\n") {
			line = strings.TrimSuffix(strings.TrimSpace(line), ",")
			if line == "" || strings.HasPrefix(strings.ToUpper(line), "PRIMARY KEY") {
				continue
			}
			cm := columnRe.FindStringSubmatch(line)
			if cm == nil {
				return nil, errz.Errorf("%s: unparseable column {%s}", s, line)
			}
			cols = append(cols, Column{Name: cm[1], Type: cm[2], Nullable: cm[3] == ""})
		}
		tables[m[1]] = cols
	}
	return tables, nil
}
