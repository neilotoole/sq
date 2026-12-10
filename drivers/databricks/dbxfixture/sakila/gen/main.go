// Command gen generates the Databricks Sakila data file,
// databricks-sakila-data.sql, from sq's MySQL Sakila (the sakiladb/mysql
// image), the reference for every engine's Sakila.
//
// It reads MySQL only, through the DSN in envar SQ_TEST_SRC__SAKILA_MY, for
// example mysql://sakila:p_ssW0rd@localhost:3306/sakila. Run it from the
// repo root:
//
//	go run ./drivers/databricks/dbxfixture/sakila/gen
//
// The output is deterministic: the same MySQL data gives a byte-identical
// file, so regenerating unchanged data does not change the fixture hash.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/testh/sakila"
)

const envMySQL = "SQ_TEST_SRC__SAKILA_MY"

func main() {
	out := flag.String("out", "drivers/databricks/dbxfixture/sakila/databricks-sakila-data.sql",
		"output file")
	batch := flag.Int("batch", 5000, "rows per INSERT statement")
	flag.Parse()

	if err := run(context.Background(), *out, *batch); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, out string, batch int) error {
	if batch < 1 {
		return errz.Errorf("batch size must be at least 1: %d", batch)
	}
	dsn, err := mysqlDSN(os.Getenv(envMySQL))
	if err != nil {
		return err
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return errz.Err(err)
	}
	defer db.Close()

	tableCols, err := dbxfixture.TableColumns()
	if err != nil {
		return err
	}
	pks, err := primaryKeys(ctx, db)
	if err != nil {
		return err
	}

	var (
		body   strings.Builder
		counts []string
	)
	for _, tbl := range sakila.AllTbls() {
		cols, ok := tableCols[tbl]
		if !ok {
			return errz.Errorf("table {%s} is not in the Databricks tables file", tbl)
		}
		n, werr := writeTable(ctx, db, &body, tbl, cols, pks[tbl], batch)
		if werr != nil {
			return werr
		}
		counts = append(counts, fmt.Sprintf("%s=%d", tbl, n))
		fmt.Fprintf(os.Stdout, "%-14s %6d rows\n", tbl, n)
	}

	f, err := os.Create(out)
	if err != nil {
		return errz.Err(err)
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "-- Sakila for Databricks: data.")
	fmt.Fprintln(w, "--")
	fmt.Fprintln(w, "-- Generated from sq's MySQL Sakila (sakiladb/mysql) by")
	fmt.Fprintln(w, "-- go run ./drivers/databricks/dbxfixture/sakila/gen. Do not edit.")
	fmt.Fprintln(w, "--")
	fmt.Fprintln(w, "-- rows: "+strings.Join(counts, " "))
	_, _ = w.WriteString(body.String())
	if err = w.Flush(); err != nil {
		_ = f.Close()
		return errz.Err(err)
	}
	return errz.Err(f.Close())
}

// mysqlDSN converts a mysql:// location to a go-sql-driver DSN that reads
// timestamps as stored: in UTC, with parseTime. The location's query
// parameters, such as tls, are kept; the settings above override them.
func mysqlDSN(loc string) (string, error) {
	u, err := url.Parse(loc)
	if err != nil || u.Scheme != "mysql" {
		return "", errz.Errorf("envar {%s} must be a mysql:// location", envMySQL)
	}
	cfg, err := mysql.ParseDSN("/?" + u.RawQuery)
	if err != nil {
		// Not err itself: it could echo part of the location.
		return "", errz.Errorf("envar {%s} has an invalid query string", envMySQL)
	}
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.Net = "tcp"
	cfg.Addr = u.Host
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	cfg.Params["time_zone"] = "'+00:00'"
	return cfg.FormatDSN(), nil
}

// primaryKeys returns each table's primary key columns, in key order.
func primaryKeys(ctx context.Context, db *sql.DB) (map[string][]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT table_name, column_name FROM information_schema.key_column_usage
WHERE table_schema = DATABASE() AND constraint_name = 'PRIMARY'
ORDER BY table_name, ordinal_position`)
	if err != nil {
		return nil, errz.Err(err)
	}
	defer rows.Close()

	pks := map[string][]string{}
	for rows.Next() {
		var tbl, col string
		if err = rows.Scan(&tbl, &col); err != nil {
			return nil, errz.Err(err)
		}
		pks[tbl] = append(pks[tbl], col)
	}
	return pks, errz.Err(rows.Err())
}

// writeTable writes tbl's rows, ordered by primary key, as INSERT
// statements of up to batch rows each, and returns the row count.
func writeTable(ctx context.Context, db *sql.DB, w *strings.Builder, tbl string,
	cols []dbxfixture.Column, pk []string, batch int,
) (int, error) {
	if len(pk) == 0 {
		return 0, errz.Errorf("table {%s} has no primary key", tbl)
	}
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = "`" + c.Name + "`"
	}
	// Table and column names come from the embedded tables file and MySQL's
	// own metadata, not from input.
	q := "SELECT " + strings.Join(names, ", ") + " FROM `" + tbl + "` ORDER BY `" + //nolint:gosec // See above.
		strings.Join(pk, "`, `") + "`"

	rows, err := db.QueryContext(ctx, q) //nolint:gosec // Names are not input; see above.
	if err != nil {
		return 0, errz.Wrapf(err, "query {%s}", tbl)
	}
	defer rows.Close()

	n := 0
	for rows.Next() {
		dests := make([]any, len(cols))
		for i, c := range cols {
			dests[i] = scanDest(c.Type)
		}
		if err = rows.Scan(dests...); err != nil {
			return 0, errz.Wrapf(err, "scan {%s}", tbl)
		}

		if n%batch == 0 {
			if n > 0 {
				w.WriteString(";\n")
			}
			w.WriteString("\nINSERT INTO ")
			w.WriteString(tbl)
			w.WriteString(" VALUES\n")
		} else {
			w.WriteString(",\n")
		}

		w.WriteString("(")
		for i, c := range cols {
			if i > 0 {
				w.WriteString(", ")
			}
			lit, lerr := literal(c.Type, scanned(dests[i]))
			if lerr != nil {
				return 0, errz.Wrapf(lerr, "%s.%s", tbl, c.Name)
			}
			w.WriteString(lit)
		}
		w.WriteString(")")
		n++
	}
	if err = rows.Err(); err != nil {
		return 0, errz.Wrapf(err, "read {%s}", tbl)
	}
	if n > 0 {
		w.WriteString(";\n")
	}
	return n, nil
}

// scanDest returns a scan destination for a column of the given Databricks
// type.
func scanDest(dbxType string) any {
	switch strings.ToUpper(dbxType) {
	case "BOOLEAN":
		return &sql.NullBool{}
	case "INT", "SMALLINT", "BIGINT":
		return &sql.NullInt64{}
	case "TIMESTAMP_NTZ":
		return &sql.NullTime{}
	case "BINARY":
		return &[]byte{}
	default:
		// DECIMAL, strings, and ARRAY<STRING> (a MySQL SET) scan as text.
		return &sql.NullString{}
	}
}

// scanned returns the Go value in a scan destination, or nil for NULL.
func scanned(dest any) any {
	switch d := dest.(type) {
	case *sql.NullBool:
		if d.Valid {
			return d.Bool
		}
	case *sql.NullInt64:
		if d.Valid {
			return d.Int64
		}
	case *sql.NullTime:
		if d.Valid {
			return d.Time
		}
	case *sql.NullString:
		if d.Valid {
			return d.String
		}
	case *[]byte:
		if *d != nil {
			return *d
		}
	}
	return nil
}
