package dbxfixture

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/sakila"
)

// wantFKs are the 22 foreign keys of sq's MySQL Sakila.
var wantFKs = []string{
	"fk_address_city", "fk_city_country", "fk_customer_address", "fk_customer_store",
	"fk_film_actor_actor", "fk_film_actor_film", "fk_film_category_category",
	"fk_film_category_film", "fk_film_language", "fk_film_language_original",
	"fk_inventory_film", "fk_inventory_store", "fk_payment_customer", "fk_payment_rental",
	"fk_payment_staff", "fk_rental_customer", "fk_rental_inventory", "fk_rental_staff",
	"fk_staff_address", "fk_staff_store", "fk_store_address", "fk_store_staff",
}

func TestSakilaFiles(t *testing.T) {
	st, err := loadStages()
	require.NoError(t, err)
	tables, constraints, views := st.tables, st.constraints, st.views
	require.Len(t, st.data, 23)
	require.Equal(t, sakila.TblPaymentCount, st.expectedRows["payment"])
	require.Len(t, st.expectedRows, 16)

	var tblNames []string
	for _, s := range tables {
		m := createTableRe.FindStringSubmatch(s.SQL)
		require.NotNil(t, m, s.String())
		tblNames = append(tblNames, m[1])
	}
	require.Equal(t, sakila.AllTbls(), tblNames)

	viewRe := regexp.MustCompile(`(?is)^CREATE\s+VIEW\s+(\w+)\s+AS\s`)
	var viewNames []string
	for _, s := range views {
		m := viewRe.FindStringSubmatch(s.SQL)
		require.NotNil(t, m, s.String())
		viewNames = append(viewNames, m[1])
	}
	require.Equal(t, sakila.AllViews(), viewNames)

	consRe := regexp.MustCompile(`(?i)ADD\s+CONSTRAINT\s+(\w+)\s`)
	var fks, checks []string
	for _, stmts := range constraints {
		for _, s := range stmts {
			m := consRe.FindStringSubmatch(s.SQL)
			require.NotNil(t, m, s.String())
			if strings.HasPrefix(m[1], "fk_") {
				fks = append(fks, m[1])
			} else {
				checks = append(checks, m[1])
			}
		}
	}
	slices.Sort(fks)
	slices.Sort(checks)
	require.Equal(t, wantFKs, fks)
	require.Equal(t, []string{"CHECK_special_features", "CHECK_special_rating"}, checks)

	for _, file := range sakilaFiles {
		b, err := sakilaFS.ReadFile(file)
		require.NoError(t, err)
		src := string(b)
		require.NotContains(t, strings.ToUpper(src), "CREATE INDEX", file)
		require.NotContains(t, src, "sq_test_", file)
		require.NotContains(t, src, "workspace.", file)
		for _, s := range splitStatements(file, src) {
			if strings.HasPrefix(strings.ToUpper(s.SQL), "CREATE TABLE") {
				require.NotRegexp(t, `(?i)\sDEFAULT\s`, s.SQL, s.String())
			}
		}
	}

	cols, err := TableColumns()
	require.NoError(t, err)
	var n int
	for _, tc := range cols {
		n += len(tc)
	}
	require.Equal(t, 89, n)
	require.Equal(t, []Column{
		{Name: "actor_id", Type: "INT"},
		{Name: "first_name", Type: "VARCHAR(45)"},
		{Name: "last_name", Type: "VARCHAR(45)"},
		{Name: "last_update", Type: "TIMESTAMP_NTZ"},
	}, cols["actor"])
	require.Equal(t, Column{Name: "special_features", Type: "ARRAY<STRING>", Nullable: true},
		cols["film"][11])

	h, err := sakilaHash()
	require.NoError(t, err)
	require.Len(t, h, 8)
}

func TestSplitStatements(t *testing.T) {
	src := `-- a comment; with a semicolon
CREATE TABLE a (x STRING);
INSERT INTO a VALUES ('semi;colon'), ('it''s'), ('it\'s'), ('ends with backslash\\');
  -- indented comment
INSERT INTO a VALUES ('line
-- not a comment, inside a string
continues');

`
	got := splitStatements("f.sql", src)
	require.Len(t, got, 3)
	require.Equal(t, "CREATE TABLE a (x STRING)", got[0].SQL)
	require.Equal(t, `INSERT INTO a VALUES ('semi;colon'), ('it''s'), ('it\'s'), ('ends with backslash\\')`,
		got[1].SQL)
	require.Contains(t, got[2].SQL, "-- not a comment, inside a string")
	for i, s := range got {
		require.Equal(t, i+1, s.Ordinal)
		require.Equal(t, "f.sql", s.File)
	}
	require.Equal(t, "f.sql statement 2", got[1].String())
}

func TestParseRowCounts(t *testing.T) {
	counts, err := parseRowCounts("-- header\n-- rows: actor=200 payment=16049\nINSERT INTO x VALUES (1);\n")
	require.NoError(t, err)
	require.Equal(t, map[string]int{"actor": 200, "payment": 16049}, counts)

	counts, err = parseRowCounts("-- placeholder\n")
	require.NoError(t, err)
	require.Empty(t, counts)

	_, err = parseRowCounts("-- rows: actor=x\n")
	require.Error(t, err)
}
