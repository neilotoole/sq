package dbxfixture

// Parity tests compare the Databricks Sakila fixture with sq's MySQL Sakila
// (sakiladb/mysql), the reference: every column's type and nullability,
// every row of every table, and every view's full result. They are
// dev-time checks for porting: they need both SQ_TEST_SRC__SAKILA_DBX and
// SQ_TEST_SRC__SAKILA_MY, which no CI job has together. They only read
// MySQL.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

const envMySQL = "SQ_TEST_SRC__SAKILA_MY"

// testContext returns a context that ends before the test binary's
// deadline, so that a statement stuck on the warehouse is canceled on the
// server, and cleanups still run, before "go test -timeout" kills the
// process. The margin is 3 minutes (a statement's submit, its cancel and
// drain, then a cleanup statement), or a quarter of the time left if that
// is less, so that a short -timeout still leaves time to run.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx := context.Background()
	if dl, ok := t.Deadline(); ok {
		margin := min(3*time.Minute, time.Until(dl)/4)
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, dl.Add(-margin))
		t.Cleanup(cancel)
	}
	return ctx
}

// parityPageSize is how many rows a Databricks page query returns: well
// within one inline result chunk.
const parityPageSize = 1000

// parity holds connections to both Sakila copies.
type parity struct {
	ctx     context.Context
	fx      *Fixture
	my      *sql.DB
	catalog string
}

func newParity(t *testing.T) *parity {
	t.Helper()
	tu.SkipShort(t, true)
	cfg, skip, err := LoadConfig()
	require.NoError(t, err)
	if skip != "" {
		t.Skip(skip)
	}
	myLoc := os.Getenv(envMySQL)
	if strings.TrimSpace(myLoc) == "" {
		t.Skipf("envar {%s} is not set", envMySQL)
	}

	u, err := url.Parse(myLoc)
	if err != nil || u.Scheme != "mysql" {
		// Not err itself: it would echo the location, password included.
		t.Fatalf("envar {%s} must be a mysql:// location", envMySQL)
	}
	// Keep the location's query parameters, such as tls.
	mc, err := mysql.ParseDSN("/?" + u.RawQuery)
	if err != nil {
		t.Fatalf("envar {%s} has an invalid query string", envMySQL)
	}
	mc.User = u.User.Username()
	mc.Passwd, _ = u.User.Password()
	mc.Net = "tcp"
	mc.Addr = u.Host
	mc.DBName = strings.TrimPrefix(u.Path, "/")
	if mc.Params == nil {
		mc.Params = map[string]string{}
	}
	mc.Params["time_zone"] = "'+00:00'"
	my, err := sql.Open("mysql", mc.FormatDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = my.Close() })

	ctx := testContext(t)
	catalog, _, err := Ensure(ctx)
	require.NoError(t, Redact(err))
	fx, err := New(cfg)
	require.NoError(t, err)
	return &parity{ctx: ctx, fx: fx, my: my, catalog: catalog}
}

// dbxRows returns every row of q, a SELECT ordered by orderBy, paging with
// LIMIT and OFFSET. NULL is "<NULL>".
func (p *parity) dbxRows(t *testing.T, q, orderBy string) [][]string {
	t.Helper()
	var out [][]string
	for offset := 0; ; offset += parityPageSize {
		page := fmt.Sprintf("%s ORDER BY %s LIMIT %d OFFSET %d", q, orderBy, parityPageSize, offset)
		rows, err := p.fx.Query(p.ctx, p.catalog, page)
		require.NoError(t, Redact(err), page)
		for _, r := range rows {
			row := make([]string, len(r))
			for i, v := range r {
				row[i] = "<NULL>"
				if v != nil {
					row[i] = *v
				}
			}
			out = append(out, row)
		}
		if len(rows) < parityPageSize {
			return out
		}
	}
}

// myRows returns every row of q on MySQL. NULL is "<NULL>".
func (p *parity) myRows(t *testing.T, q string) [][]string {
	t.Helper()
	rows, err := p.my.QueryContext(p.ctx, q)
	require.NoError(t, err, q)
	defer rows.Close()
	cols, err := rows.Columns()
	require.NoError(t, err)
	var out [][]string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		dests := make([]any, len(cols))
		for i := range vals {
			dests[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(dests...))
		row := make([]string, len(cols))
		for i, v := range vals {
			row[i] = "<NULL>"
			if v.Valid {
				row[i] = v.String
			}
		}
		out = append(out, row)
	}
	require.NoError(t, rows.Err())
	return out
}

// mysqlToDatabricks maps a MySQL column_type to the Databricks
// full_data_type the spec's mapping gives.
func mysqlToDatabricks(colType string) string {
	switch t := strings.ToLower(colType); {
	case t == "tinyint(1)":
		return "boolean"
	case t == "tinyint unsigned", t == "smallint":
		return "smallint"
	case t == "smallint unsigned", t == "mediumint unsigned", t == "int", t == "year":
		return "int"
	case t == "text":
		return "string"
	case t == "blob":
		return "binary"
	case t == "timestamp", t == "datetime":
		return "timestamp_ntz"
	case strings.HasPrefix(t, "enum("):
		return "varchar(5)"
	case strings.HasPrefix(t, "set("):
		return "array<string>"
	default: // varchar(n), char(n), decimal(p,s)
		return t
	}
}

func TestParitySchema(t *testing.T) {
	p := newParity(t)

	want := map[string]string{}
	for _, r := range p.myRows(t, `SELECT c.table_name, c.column_name, c.column_type, c.is_nullable
FROM information_schema.columns c JOIN information_schema.tables tb
  ON tb.table_schema = c.table_schema AND tb.table_name = c.table_name
WHERE c.table_schema = DATABASE() AND tb.table_type = 'BASE TABLE'`) {
		want[r[0]+"."+r[1]] = mysqlToDatabricks(r[2]) + " " + r[3]
	}
	require.Len(t, want, 89)

	got := map[string]string{}
	for _, r := range p.dbxRows(t, `SELECT c.table_name, c.column_name, c.full_data_type, c.is_nullable
FROM information_schema.columns c JOIN information_schema.tables tb
  ON tb.table_schema = c.table_schema AND tb.table_name = c.table_name
WHERE c.table_schema = 'sakila' AND tb.table_type <> 'VIEW'
  AND c.table_name IN ('`+strings.Join(sakila.AllTbls(), "', '")+`')`, "c.table_name, c.column_name") {
		got[r[0]+"."+r[1]] = strings.ToLower(r[2]) + " " + r[3]
	}
	require.Equal(t, want, got)
}

// parityColumns returns, for each column of tbl, the select expression that
// renders it the same way on both engines.
func parityColumns(t *testing.T, tbl string) (dbx, my []string, pk string) {
	t.Helper()
	cols, err := TableColumns()
	require.NoError(t, err)
	for _, c := range cols[tbl] {
		name := c.Name
		switch c.Type {
		case "TIMESTAMP_NTZ":
			dbx = append(dbx, "date_format("+name+", 'yyyy-MM-dd HH:mm:ss')")
			my = append(my, "DATE_FORMAT(`"+name+"`, '%Y-%m-%d %H:%i:%s')")
		case "BOOLEAN":
			dbx = append(dbx, "CAST("+name+" AS INT)")
			my = append(my, "`"+name+"`")
		case "BINARY":
			dbx = append(dbx, "hex("+name+")")
			my = append(my, "HEX(`"+name+"`)")
		case "ARRAY<STRING>":
			dbx = append(dbx, "array_join("+name+", ',')")
			my = append(my, "`"+name+"`")
		default:
			dbx = append(dbx, "CAST("+name+" AS STRING)")
			my = append(my, "`"+name+"`")
		}
	}
	return dbx, my, sakilaPK[tbl]
}

// sakilaPK holds each table's primary key columns.
var sakilaPK = map[string]string{
	"actor": "actor_id", "address": "address_id", "category": "category_id", "city": "city_id",
	"country": "country_id", "customer": "customer_id", "film": "film_id",
	"film_actor": "actor_id, film_id", "film_category": "film_id, category_id",
	"film_text": "film_id", "inventory": "inventory_id", "language": "language_id",
	"payment": "payment_id", "rental": "rental_id", "staff": "staff_id", "store": "store_id",
}

func TestParityData(t *testing.T) {
	p := newParity(t)
	for _, tbl := range sakila.AllTbls() {
		t.Run(tbl, func(t *testing.T) {
			dbxCols, myCols, pk := parityColumns(t, tbl)
			// Alias every expression: Spark names CAST(x AS STRING) "x",
			// which would make ORDER BY x sort the string.
			for i := range dbxCols {
				dbxCols[i] += " AS c" + strconv.Itoa(i)
			}
			got := p.dbxRows(t, "SELECT "+strings.Join(dbxCols, ", ")+" FROM "+tbl, pk)
			want := p.myRows(t, "SELECT "+strings.Join(myCols, ", ")+" FROM `"+tbl+"` ORDER BY "+pk)
			require.Len(t, got, len(want))
			for i := range want {
				require.Equal(t, want[i], got[i], "%s row %d", tbl, i)
			}
		})
	}
}

// decimalRe matches a decimal number rendered by either engine.
var decimalRe = regexp.MustCompile(`^-?\d+\.\d+$`)

// normalize renders decimals with two places, since the engines disagree on
// the scale of SUM over DECIMAL(5,2).
func normalize(rows [][]string) [][]string {
	for _, r := range rows {
		for i, v := range r {
			if decimalRe.MatchString(v) {
				if f, err := strconv.ParseFloat(v, 64); err == nil {
					r[i] = strconv.FormatFloat(f, 'f', 2, 64)
				}
			}
		}
	}
	return rows
}

func TestParityViews(t *testing.T) {
	p := newParity(t)
	testCases := []struct {
		view, cols, orderBy string
	}{
		{"actor_info", "actor_id, first_name, last_name, film_info", "actor_id"},
		{"customer_list", "ID, name, address, `zip code`, phone, city, country, notes, SID", "ID"},
		{"film_list", "FID, title, description, category, price, length, rating, actors", "FID, category"},
		{
			"nicer_but_slower_film_list", "FID, title, description, category, price, length, rating, actors",
			"FID, category",
		},
		{"sales_by_film_category", "category, total_sales", "category"},
		{"sales_by_store", "store, manager, total_sales", "store"},
		{"staff_list", "ID, name, address, `zip code`, phone, city, country, SID", "ID"},
	}
	start := time.Now()
	for _, tc := range testCases {
		t.Run(tc.view, func(t *testing.T) {
			got := normalize(p.dbxRows(t, "SELECT "+tc.cols+" FROM "+tc.view, tc.orderBy))
			want := normalize(p.myRows(t, "SELECT "+tc.cols+" FROM "+tc.view+" ORDER BY "+tc.orderBy))
			require.Len(t, got, len(want))
			for i := range want {
				require.Equal(t, want[i], got[i], "%s row %d", tc.view, i)
			}
		})
	}
	t.Logf("views compared in %s", time.Since(start).Round(time.Second))
}
