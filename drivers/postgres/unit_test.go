package postgres

import (
	"cmp"
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/execz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// pgLoc is a sample postgres connection location for unit tests
// that don't actually open a connection.
const pgLoc = "postgres://alice:secret@localhost:5432/sakila"

// TestProvider_DriverFor verifies that the Provider returns a driver
// for the postgres type and rejects other types.
func TestProvider_DriverFor(t *testing.T) {
	p := &Provider{Log: lg.Discard()}

	drvr, err := p.DriverFor(drivertype.Pg)
	require.NoError(t, err)
	require.NotNil(t, drvr)

	_, err = p.DriverFor(drivertype.Type("mysql"))
	require.Error(t, err)
}

// TestDriver_StaticMetadata exercises the pure, connection-free
// accessors on the driver.
func TestDriver_StaticMetadata(t *testing.T) {
	d := &driveri{log: lg.Discard()}

	md := d.DriverMetadata()
	require.Equal(t, drivertype.Pg, md.Type)
	require.True(t, md.IsSQL)
	require.False(t, md.IsEmbeddedSQL)
	require.Equal(t, 5432, md.DefaultPort)

	dlct := d.Dialect()
	require.Equal(t, drivertype.Pg, dlct.Type)
	require.Equal(t, 1000, dlct.MaxBatchValues)
	require.True(t, dlct.Catalog)

	shape := d.LocationShape()
	require.Equal(t, drivertype.Pg, shape.Type)
	require.Equal(t, []string{"postgres"}, shape.Schemes)
	require.NotEmpty(t, shape.Segments)

	params := d.ConnParams()
	require.Contains(t, params, "sslmode")
	require.Contains(t, params, "connect_timeout")

	require.NotNil(t, d.ErrWrapFunc())
}

// TestConnParams_Classified checks that sq knows whether the value of each param
// that it suggests can be shown.
func TestConnParams_Classified(t *testing.T) {
	d := &driveri{log: lg.Discard()}
	for key := range d.ConnParams() {
		require.NotEqual(t, location.ParamUnlisted, location.ClassifyParam(drivertype.Pg, key), key)
	}
}

// TestDriver_Renderer verifies the postgres-specific renderer overrides.
func TestDriver_Renderer(t *testing.T) {
	d := &driveri{log: lg.Discard()}
	r := d.Renderer()
	require.NotNil(t, r)
	require.Equal(t, "current_schema", r.FunctionNames[ast.FuncNameSchema])
	require.Equal(t, "current_database", r.FunctionNames[ast.FuncNameCatalog])
	require.Contains(t, r.FunctionOverrides, ast.FuncNameAvg)
	require.Contains(t, r.FunctionOverrides, ast.FuncNameSum)
}

// TestDriver_ValidateSource verifies the type guard.
func TestDriver_ValidateSource(t *testing.T) {
	d := &driveri{log: lg.Discard()}

	src := &source.Source{Handle: "@h", Location: location.Parse(drivertype.Pg, pgLoc)}
	got, err := d.ValidateSource(src)
	require.NoError(t, err)
	require.Same(t, src, got)

	_, err = d.ValidateSource(&source.Source{
		Handle: "@h", Location: location.Parse(drivertype.Type("mysql"), ""),
	})
	require.Error(t, err)
}

// TestDriver_AlterTableColumnKinds confirms the not-implemented stub.
func TestDriver_AlterTableColumnKinds(t *testing.T) {
	d := &driveri{log: lg.Discard()}
	err := d.AlterTableColumnKinds(t.Context(), nil, "tbl", nil, nil)
	require.Error(t, err)
}

func TestDbTypeNameFromKind(t *testing.T) {
	testCases := map[kind.Kind]string{ //nolint:exhaustive // unsupported kinds panic; verified separately.
		kind.Unknown:  "TEXT",
		kind.Text:     "TEXT",
		kind.Int:      "BIGINT",
		kind.Float:    "DOUBLE PRECISION",
		kind.Decimal:  "DECIMAL",
		kind.Bool:     "BOOLEAN",
		kind.Datetime: "TIMESTAMP",
		kind.Time:     "TIME",
		kind.Date:     "DATE",
		kind.Bytes:    "BYTEA",
	}
	for knd, want := range testCases {
		require.Equal(t, want, dbTypeNameFromKind(knd), "kind %s", knd)
	}

	// An unsupported kind must panic.
	require.Panics(t, func() {
		_ = dbTypeNameFromKind(kind.Null)
	})
}

func TestBuildCreateTableStmt(t *testing.T) {
	tblDef := schema.NewTable(
		"person",
		[]string{"id", "name"},
		[]kind.Kind{kind.Int, kind.Text},
	)
	got := buildCreateTableStmt(tablefq.New("person"), tblDef)
	require.Contains(t, got, `CREATE TABLE "person"`)
	require.Contains(t, got, `"id" BIGINT`)
	require.Contains(t, got, `"name" TEXT`)
	require.NotContains(t, got, "NOT NULL")

	// With NotNull set, the DEFAULT clause and NOT NULL are emitted.
	for _, col := range tblDef.Cols {
		col.NotNull = true
	}
	got = buildCreateTableStmt(tablefq.New("person"), tblDef)
	require.Contains(t, got, `"id" BIGINT DEFAULT 0 NOT NULL`)
	require.Contains(t, got, `"name" TEXT DEFAULT '' NOT NULL`)

	// With PKColName set, an inline PRIMARY KEY is emitted after the
	// DEFAULT / NOT NULL block (#1029).
	tblDef.PKColName = "id"
	got = buildCreateTableStmt(tablefq.New("person"), tblDef)
	require.Contains(t, got, `"id" BIGINT DEFAULT 0 NOT NULL PRIMARY KEY`)
	require.NotContains(t, got, `"name" TEXT DEFAULT '' NOT NULL PRIMARY KEY`)
}

func TestBuildUpdateStmt(t *testing.T) {
	got, err := buildUpdateStmt(tablefq.New("person"), []string{"name", "age"}, "id = 1")
	require.NoError(t, err)
	require.Equal(t, `UPDATE "person" SET "name" = $1, "age" = $2 WHERE id = 1`, got)

	// No WHERE clause.
	got, err = buildUpdateStmt(tablefq.New("person"), []string{"name"}, "")
	require.NoError(t, err)
	require.Equal(t, `UPDATE "person" SET "name" = $1`, got)

	// Only the question marks of the WHERE clause are placeholders.
	got, err = buildUpdateStmt(tablefq.T{Schema: "s?", Table: "t?"}, []string{"a?", "b"}, "x = ? AND y = ?")
	require.NoError(t, err)
	require.Equal(t, `UPDATE "s?"."t?" SET "a?" = $1, "b" = $2 WHERE x = $3 AND y = $4`, got)

	// Empty cols is an error.
	_, err = buildUpdateStmt(tablefq.New("person"), nil, "")
	require.Error(t, err)
}

func TestKindFromDBTypeName(t *testing.T) {
	log := lg.Discard()
	testCases := map[string]kind.Kind{
		"":                            kind.Unknown,
		"INT":                         kind.Int,
		"int4":                        kind.Int,
		"BIGINT":                      kind.Int,
		"VARCHAR":                     kind.Text,
		"character varying":           kind.Text,
		"TEXT":                        kind.Text,
		"BYTEA":                       kind.Bytes,
		"BOOL":                        kind.Bool,
		"TIMESTAMP":                   kind.Datetime,
		"timestamp without time zone": kind.Datetime,
		"TIME":                        kind.Time,
		"DATE":                        kind.Date,
		"INTERVAL":                    kind.Text,
		"FLOAT8":                      kind.Float,
		"DOUBLE PRECISION":            kind.Float,
		"UUID":                        kind.UUID,
		"NUMERIC":                     kind.Decimal,
		"MONEY":                       kind.Decimal,
		"JSONB":                       kind.Text,
		"VARBIT":                      kind.Text,
		"XML":                         kind.Text,
		"POINT":                       kind.Text,
		"INET":                        kind.Text,
		"USER-DEFINED":                kind.Text,
		"TSVECTOR":                    kind.Text,
		"ARRAY":                       kind.Text,
		"SOME_UNKNOWN_TYPE":           kind.Unknown,
	}
	for dbType, want := range testCases {
		require.Equal(t, want, kindFromDBTypeName(log, "col", dbType), "dbType %q", dbType)
	}
}

func TestToNullableScanType(t *testing.T) {
	log := lg.Discard()
	testCases := []struct {
		scanType reflect.Type
		dbType   string
		knd      kind.Kind
		want     reflect.Type
	}{
		{sqlz.RTypeInt64, "INT8", kind.Int, sqlz.RTypeNullInt64},
		{sqlz.RTypeFloat64, "FLOAT8", kind.Float, sqlz.RTypeNullFloat64},
		{sqlz.RTypeString, "TEXT", kind.Text, sqlz.RTypeNullString},
		{sqlz.RTypeBool, "BOOL", kind.Bool, sqlz.RTypeNullBool},
		{sqlz.RTypeTime, "TIMESTAMP", kind.Datetime, sqlz.RTypeNullTime},
		{sqlz.RTypeBytes, "BYTEA", kind.Bytes, sqlz.RTypeBytes},
		{sqlz.RTypeDecimal, "NUMERIC", kind.Decimal, sqlz.RTypeNullDecimal},
		// Unrecognized scan type (reflect type of `any`) falls through to
		// the db-type-name switch.
		{reflect.TypeFor[any](), "NUMERIC", kind.Decimal, sqlz.RTypeNullDecimal},
		{reflect.TypeFor[any](), "UUID", kind.UUID, sqlz.RTypeNullString},
		{reflect.TypeFor[any](), "", kind.Unknown, sqlz.RTypeNullString},
		{reflect.TypeFor[any](), "WIDGET", kind.Unknown, sqlz.RTypeNullString},
	}
	for _, tc := range testCases {
		got := toNullableScanType(log, "col", tc.dbType, tc.knd, tc.scanType)
		require.Equal(t, tc.want, got, "dbType %q scanType %s", tc.dbType, tc.scanType)
	}
}

func TestTblfmt(t *testing.T) {
	require.Equal(t, `"actor"`, tblfmt(tablefq.New("actor")))
}

func TestGetPoolConfig(t *testing.T) {
	// Basic parse.
	src := &source.Source{Handle: "@h", Location: location.Parse(drivertype.Pg, pgLoc)}
	cfg, err := getPoolConfig(src, false)
	require.NoError(t, err)
	require.Equal(t, "sakila", cfg.ConnConfig.Database)

	// Catalog override rewrites the database in the connection string.
	src2 := &source.Source{
		Handle: "@h", Location: location.Parse(drivertype.Pg, pgLoc), Catalog: "other_db",
	}
	cfg2, err := getPoolConfig(src2, false)
	require.NoError(t, err)
	require.Equal(t, "other_db", cfg2.ConnConfig.Database)

	// includeConnTimeout sets connect_timeout in the conn string.
	src3 := &source.Source{Handle: "@h", Location: location.Parse(drivertype.Pg, pgLoc)}
	src3.Options = options.Options{driver.OptConnOpenTimeout.Key(): 7 * time.Second}
	cfg3, err := getPoolConfig(src3, true)
	require.NoError(t, err)
	require.Equal(t, 7*time.Second, cfg3.ConnConfig.ConnectTimeout)

	// A malformed location is an error.
	_, err = getPoolConfig(&source.Source{
		Handle: "@h", Location: location.Parse(drivertype.Pg, "://bad"),
	}, false)
	require.Error(t, err)
}

func TestGetPoolConfig_CatalogOverrideURL(t *testing.T) {
	for _, tc := range []struct {
		name, location, wantAppName string
	}{
		{
			name:        "query_aliases",
			location:    pgLoc + "?%64bname=original&database=original&application_name=sq+catalog%20override",
			wantAppName: "sq+catalog override",
		},
		{
			name:        "hostless",
			location:    "postgres://alice@/sakila?host=localhost&dbname=sakila&application_name=hostless",
			wantAppName: "hostless",
		},
		{
			name:        "literal_hash",
			location:    pgLoc + "?sslmode=disable&dbname=original#archive&application_name=sq#catalog",
			wantAppName: "sq#catalog",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &source.Source{Location: location.Parse(drivertype.None, tc.location), Catalog: "other_db"}
			for _, includeConnTimeout := range []bool{false, true} {
				cfg, err := getPoolConfig(src, includeConnTimeout)
				require.NoError(t, err)
				require.Equal(t, "other_db", cfg.ConnConfig.Database)
				require.Equal(t, "localhost", cfg.ConnConfig.Host)
				require.Equal(t, tc.wantAppName, cfg.ConnConfig.RuntimeParams["application_name"])
			}
		})
	}
}

func TestGetPoolConfig_CatalogSearchPath(t *testing.T) {
	t.Setenv("PGOPTIONS", "")
	for _, tc := range []struct {
		name, query, catalog, schema, wantPath, wantOptions string
	}{
		{"direct", "search_path=reports", "other", "", "", ""},
		{"same_database", "search_path=reports", "sakila", "", "", ""},
		{"options", "options=-c%20search_path%3Dreports", "other", "", "", ""},
		{"escaped_equals", "options=-c%20search_path%5C%3Dreports", "other", "", "", ""},
		{
			"escaped_name", "options=-%5Cc%20search%5C_path%3Dreports%20-c%20work_mem%5C%3D4MB",
			"other", "", "", "-c work_mem\\=4MB",
		},
		{
			"mixed", "search_path=reports&options=-c%20work_mem%3D4MB%20-c%20search_path%3Dreports" +
				"%20-c%20statement_timeout%3D5000",
			"sakila", "", "", "-c work_mem=4MB -c statement_timeout=5000",
		},
		{
			"escaped", "options=-capplication_name%3Dmy%5C%20app%2B%26%20-csearch_path%3Dreports%20--search-path%3Dother",
			"other", "", "", "-capplication_name=my\\ app+&",
		},
		{"repeated", "options=-csearch_path%3Done&options=-c%20SEARCH_PATH%3Dtwo", "other", "", "", ""},
		{"no_override", "search_path=reports&options=-c%20search_path%3Dextra", "", "", "reports", "-c search_path=extra"},
		{
			"explicit_schema", "search_path=reports&options=-c%20search_path%3Dextra",
			"other", "public", "reports", "-c search_path=extra",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := &source.Source{
				Location: location.Parse(drivertype.None, pgLoc+"?"+tc.query), Catalog: tc.catalog, Schema: tc.schema,
			}
			for _, includeConnTimeout := range []bool{false, true} {
				cfg, err := getPoolConfig(src, includeConnTimeout)
				require.NoError(t, err)
				params := cfg.ConnConfig.RuntimeParams
				if tc.wantPath == "" {
					require.NotContains(t, params, "search_path")
				} else {
					require.Equal(t, tc.wantPath, params["search_path"])
				}
				require.Equal(t, tc.wantOptions, params["options"])
			}
		})
	}
}

func TestGetPoolConfig_SameCatalogUserinfo(t *testing.T) {
	src := &source.Source{
		Location: location.Parse(drivertype.None, "postgres://alice:p?ss@localhost/sakila?search_path=reports"),
		Catalog:  "sakila",
	}
	cfg, err := getPoolConfig(src, false)
	require.NoError(t, err)
	require.Equal(t, "p?ss", cfg.ConnConfig.Password)
	require.NotContains(t, cfg.ConnConfig.RuntimeParams, "search_path")
}

func TestGetPoolConfig_CatalogKeepsPGOptions(t *testing.T) {
	const opts = "-c search_path=reports"
	t.Setenv("PGOPTIONS", opts)
	cfg, err := getPoolConfig(&source.Source{Location: location.Parse(drivertype.None, pgLoc), Catalog: "other"}, false)
	require.NoError(t, err)
	require.Equal(t, opts, cfg.ConnConfig.RuntimeParams["options"])
}

func TestGetPoolConfig_PathlessURLTimeout(t *testing.T) {
	src := &source.Source{
		Location: location.Parse(drivertype.None, "postgres://localhost?dbname=sakila&application_name=sq@cli"),
		Options:  options.Options{driver.OptConnOpenTimeout.Key(): 7 * time.Second},
	}
	cfg, err := getPoolConfig(src, true)
	require.NoError(t, err)
	require.Equal(t, "localhost", cfg.ConnConfig.Host)
	require.Equal(t, "sakila", cfg.ConnConfig.Database)
	require.Equal(t, "sq@cli", cfg.ConnConfig.RuntimeParams["application_name"])
	require.Equal(t, 7*time.Second, cfg.ConnConfig.ConnectTimeout)
}

// TestGetPoolConfig_RewriteKeepsUserinfo checks that a password with a "?" in it is
// kept when the database or timeout is changed, and that a catalog's name can have
// any character in it.
func TestGetPoolConfig_RewriteKeepsUserinfo(t *testing.T) {
	const pgURL = "postgres://alice:p?ss@localhost/sakila"
	// The text is what pgx reads, whether or not the location is marked as resolved.
	for _, loc := range []location.Loc{
		location.ParseLiteral(drivertype.Pg, pgURL), location.Parse(drivertype.None, pgURL),
		location.ParseLiteral(drivertype.Pg, "postgresql://alice:p?ss@localhost/sakila"),
	} {
		for _, catalog := range []string{"", "my db/?#%", "a$$b$ c", "${env:X}"} {
			for _, timeout := range []time.Duration{0, 10 * time.Second} {
				src := &source.Source{
					Location: loc,
					Catalog:  catalog,
					Options:  options.Options{driver.OptConnOpenTimeout.Key(): timeout},
				}
				cfg, err := getPoolConfig(src, true)
				require.NoError(t, err)
				require.Equal(t, "alice", cfg.ConnConfig.User)
				require.Equal(t, "p?ss", cfg.ConnConfig.Password)
				require.Equal(t, "localhost", cfg.ConnConfig.Host)
				require.Equal(t, cmp.Or(catalog, "sakila"), cfg.ConnConfig.Database)
				require.Equal(t, timeout, cfg.ConnConfig.ConnectTimeout)
			}
		}
	}
}

// TestGetPoolConfig_RewriteMatchesPgx checks that changing the database or timeout keeps
// the login and host that pgx reads, if the login has a "?" in it that could also be read
// as the start of the params.
func TestGetPoolConfig_RewriteMatchesPgx(t *testing.T) {
	for _, loc := range []string{
		"postgres://alice:pw?x=y@h/d",
		"postgres://alice:pw?user=y@h/d", // "pw" isn't a port.
		"postgres://alice:12?x=s3cret@h/d",
		"postgres://alice:12?x=s3cret@h:1/d?application_name=a",
		"postgres://alice:12?x=s3cret@h1:1,h2:2/d",
		"postgres://alice:12?x=s3cret&y=z@h/d",
		"postgres://alice:12?user@h/d", // Not a param, as it has no "=".
		"postgres://alice:12#x=s3cret@h/d",
		"postgres://alice:?x=s3cret@h/d",
		"postgres://alice?x=y@h/d",
		"postgres://alice:12?USER=s3cret@h/d", // pgx knows "user", but not "USER".

		// Only a param after the "@" has a name that sq knows, and "x=y@h/d?sslmode=disable"
		// isn't a valid param.
		"postgres://alice:12?x=s3cret@h/d?sslmode=disable&application_name=a",
		"postgres://alice:12,x?x=s3cret@h/d?sslmode=disable&application_name=a",

		// The "@" isn't in the value of a param, so the params after it don't count.
		"postgres://alice:2024?Winter@h/d?sslmode=disable&application_name=a",
		"postgres://alice:2024?Winter@h:1,h2:2/d?sslmode=disable&application_name=a",
		"postgres://alice:?Winter@h/d?application_name=a&connect_timeout=7",
		"postgres://alice:2024?@h/d?application_name=a&sslmode=disable",
		"postgres://alice?x@h/d?application_name=a&sslmode=disable",
		"postgres://alice:12?a=b&Winter@h/d?sslmode=disable&application_name=a",

		// "pw" isn't a port, even if there's a param that replaces it.
		"postgres://alice:pw?port=5432&user=y@h/d",
		"postgres://alice:pw?port=5&x=y@h/d",
		"postgres://alice:pw?port=5432&application_name=Winter@127.0.0.1:1/d",
		"postgres://[::1?port=5432&user=y@h/d",

		// An "@" in a param of a URL that has a login is ordinary.
		"postgres://alice:pw@h?dbname=d&application_name=a@b",
	} {
		t.Run(loc, func(t *testing.T) {
			want, err := pgconn.ParseConfig(loc)
			require.NoError(t, err)
			check := func(t *testing.T, got *pgconn.Config, catalog string) {
				t.Helper()
				require.Equal(t, want.User, got.User)
				require.Equal(t, want.Password, got.Password)
				require.Equal(t, hostsOf(want), hostsOf(got))
				require.Equal(t, securityOf(want), securityOf(got))
				require.Equal(t, want.RuntimeParams, got.RuntimeParams)
				require.Equal(t, cmp.Or(catalog, "d"), got.Database)
			}

			for _, catalog := range []string{"", "x"} {
				src := &source.Source{
					Location: location.ParseLiteral(drivertype.Pg, loc),
					Catalog:  catalog,
					Options:  options.Options{driver.OptConnOpenTimeout.Key(): 7 * time.Second},
				}
				for _, includeConnTimeout := range []bool{false, true} {
					cfg, err := getPoolConfig(src, includeConnTimeout)
					require.NoError(t, err)
					check(t, &cfg.ConnConfig.Config, catalog)
				}

				cmd, err := DumpCatalogCmd(src, &ToolParams{})
				require.NoError(t, err)
				cfg, err := pgconn.ParseConfig(cmd.Args[slices.Index(cmd.Args, "-d")+1])
				require.NoError(t, err)
				check(t, cfg, catalog)
				require.Equal(t, 7*time.Second, cfg.ConnectTimeout)
			}
		})
	}
}

// TestGetPoolConfig_RewriteAmbiguousHost tests URLs in which the text before the "?" can be
// a login or a host. If sq guessed, it could send part of the password to the wrong host, or
// look it up as the name of one.
func TestGetPoolConfig_RewriteAmbiguousHost(t *testing.T) {
	for _, loc := range []string{
		// net/url rejects the text before the "?".
		"postgres://alice:12,x?user=y@h/d",
		"postgres://alice:12,x?password=s3cret@h/d",
		"postgres://alice:12%2C13?port=5432&user=y@h/d",
		"postgres://alice:%2C?port=5432&user=y@h/d",
		"postgres://a%2Cb:12?user=y@h/d",
		"postgres://[u,v],w:1?port=5432&user=y@h/d",
		"postgres://h1:1,h2?user=alice&password=p@ss",
		"postgres://%2Ftmp?user=alice&password=p@ss",

		// There's a control character, which net/url rejects if it isn't after a "#".
		"postgres://alice:2024?password=ab\tc@h/d",
		"postgres://alice:12?user=x\n@h/d",
		"postgres://alice:12?user=x@h/d\t",
		"postgres://h:1?user=alice&password=p\x7f@ss",
		"postgres://alice:12?password=a#b\tc@h/d",

		// net/url takes the "#" for the end of the host.
		"postgres://alice#1:12?password=s3cret@h/d",

		// The params aren't valid.
		"postgres://h:1?user=alice&password=abc=@ss",
		"postgres://h:1?user=alice&password=a=b@ss",
		"postgres://h:1?user=alice&password=ab&c@ss",
		"postgres://h:1?user=alice&password=ab&&c@ss",
		"postgres://h:1?user=alice&password=p @ss",
		"postgres://h:1?dbname=a=b&password=p@ss",
		"postgres://h:1?password=p@ss&x",
		"postgres://h1,h2:2?password=abc=@ss",
		"postgres://?password=abc=@ss",
		"postgres://h:1?options=-cb%3D1=@ss",
		"postgres://alice:12?user=x&Winter@h/d",
	} {
		t.Run(loc, func(t *testing.T) {
			_, err := pgconn.ParseConfig(loc)
			require.NoError(t, err)

			src := &source.Source{Location: location.ParseLiteral(drivertype.Pg, loc)}
			_, err = getPoolConfig(src, false)
			require.NoError(t, err, "no override")

			const want = "invalid PostgreSQL connection string: can't tell login from host before '?'"
			_, err = getPoolConfig(src, true)
			require.EqualError(t, err, want)
			_, err = ExecCmd(src, &ExecToolParams{})
			require.EqualError(t, err, want)
			src.Catalog = "x"
			_, err = getPoolConfig(src, false)
			require.EqualError(t, err, want)
		})
	}
}

func TestGetPoolConfig_RewriteKeepsHosts(t *testing.T) {
	for loc, want := range map[string][]hostPort{
		"postgres://h1:1,h2:2?user=alice&password=p@ss": {{"h1", 1}, {"h2", 2}},
		"postgres://h1,h2:2?user=alice&password=p@ss":   {{"h1", 5432}, {"h2", 2}},
		"postgres://h1,h2?user=alice&password=p@ss":     {{"h1", 5432}, {"h2", 5432}},
	} {
		cfg, err := getPoolConfig(&source.Source{
			Location: location.ParseLiteral(drivertype.Pg, loc+"&sslmode=disable"), Catalog: "x",
		}, true)
		require.NoError(t, err)
		require.Equal(t, want, hostsOf(&cfg.ConnConfig.Config))
		require.Equal(t, "alice", cfg.ConnConfig.User)
		require.Equal(t, "p@ss", cfg.ConnConfig.Password)
	}
}

// TestGetPoolConfig_RewriteKeepsSecurity tests that changing the URL doesn't weaken how sq
// checks the server, or logs in to it.
func TestGetPoolConfig_RewriteKeepsSecurity(t *testing.T) {
	tu.IsolatePostgres(t)
	srvr := httptest.NewTLSServer(nil)
	t.Cleanup(srvr.Close)
	dir := tu.TempDir(t)
	writePEM := func(name, typ string, data []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: data}), 0o600))
		return filepath.ToSlash(path)
	}
	ca := writePEM("ca.pem", "CERTIFICATE", srvr.Certificate().Raw)
	keyData, err := x509.MarshalPKCS8PrivateKey(srvr.TLS.Certificates[0].PrivateKey)
	require.NoError(t, err)
	clientCert := "sslcert=" + ca + "&sslkey=" + writePEM("key.pem", "PRIVATE KEY", keyData)
	service := filepath.Join(dir, "service.conf")
	require.NoError(t, os.WriteFile(service, []byte("[strict]\nsslmode=verify-full\nrequire_auth=scram-sha-256\n"), 0o600))
	t.Setenv("PGSERVICEFILE", service)

	for _, params := range []string{
		"sslmode=disable",
		"sslmode=require",
		"sslmode=verify-ca&sslrootcert=" + ca,
		"sslmode=verify-full&sslrootcert=" + ca,
		"sslmode=verify-full&sslrootcert=system",
		"sslmode=require&sslnegotiation=direct",
		"sslmode=require&sslcertmode=disable",
		"sslmode=require&sslsni=0",
		"sslmode=require&passfile=" + filepath.ToSlash(filepath.Join(dir, "pgpass")),
		clientCert,
		clientCert + "&sslpassword=hunter2",
		"sslmode=require&channel_binding=require",
		"require_auth=scram-sha-256",
		"target_session_attrs=read-write",
		"min_protocol_version=3.2",
		"max_protocol_version=3.2",
		"krbsrvname=x&krbspn=y",
		"service=strict",
	} {
		t.Run(params, func(t *testing.T) {
			plain, err := pgconn.ParseConfig("postgres://alice:pw@h1,h2/d")
			require.NoError(t, err)
			for _, loc := range []string{
				"postgres://alice:pw@h1,h2/d?" + params,
				"postgres://alice:12?x=y@h1,h2/d?" + params,
				"postgres://h1,h2/d?user=alice&password=pw&" + params,
			} {
				want, err := pgconn.ParseConfig(loc)
				require.NoError(t, err)
				require.NotEqual(t, securityOf(plain), securityOf(want), "the param has no effect")

				for _, catalog := range []string{"", "x"} {
					src := &source.Source{
						Location: location.ParseLiteral(drivertype.Pg, loc), Catalog: catalog,
						Options: options.Options{driver.OptConnOpenTimeout.Key(): 7 * time.Second},
					}
					cfg, err := getPoolConfig(src, true)
					require.NoError(t, err)
					require.Equal(t, securityOf(want), securityOf(&cfg.ConnConfig.Config))
					// securityOf can't see some of them, such as the path of a certificate.
					require.Contains(t, cfg.ConnString(), params)

					cmd, err := DumpCatalogCmd(src, &ToolParams{})
					require.NoError(t, err)
					got, err := pgconn.ParseConfig(cmd.Args[slices.Index(cmd.Args, "-d")+1])
					require.NoError(t, err)
					require.Equal(t, securityOf(want), securityOf(got))
				}
			}
		})
	}
}

// TestGetPoolConfig_RewriteKeepsMaskedParam checks that a URL is still changed as pgx
// reads it if a param is masked because it has a "=" in it.
func TestGetPoolConfig_RewriteKeepsMaskedParam(t *testing.T) {
	const loc = "postgres://alice:p?ss@h/d?application_name=a%3Db"
	for _, tc := range []struct {
		catalog            string
		includeConnTimeout bool
		want               string
	}{
		{"x", false, "postgres://alice:p?ss@h/x?application_name=a%3Db"},
		{"", true, loc + "&connect_timeout=7"},
		{"x", true, "postgres://alice:p?ss@h/x?application_name=a%3Db&connect_timeout=7"},
	} {
		cfg, err := getPoolConfig(&source.Source{
			Location: location.ParseLiteral(drivertype.Pg, loc),
			Catalog:  tc.catalog,
			Options:  options.Options{driver.OptConnOpenTimeout.Key(): 7 * time.Second},
		}, tc.includeConnTimeout)
		require.NoError(t, err, tc.want)
		require.Equal(t, tc.want, cfg.ConnString())
		require.Equal(t, "alice", cfg.ConnConfig.User)
		require.Equal(t, "p?ss", cfg.ConnConfig.Password)
		require.Equal(t, "h", cfg.ConnConfig.Host)
		require.Equal(t, "a=b", cfg.ConnConfig.RuntimeParams["application_name"])
	}
}

// TestGetPoolConfig_RewriteText checks the text that sq gives to pgx and to tools
// such as pg_dump. The old value of a param that's replaced isn't left in it.
func TestGetPoolConfig_RewriteText(t *testing.T) {
	cfg, err := getPoolConfig(&source.Source{
		Location: location.ParseLiteral(drivertype.Pg,
			"postgres://h?connect_timeout=5&SEARCH_PATH=a&application_name=%41&dbname=old"),
		Catalog: "new",
		Options: options.Options{driver.OptConnOpenTimeout.Key(): 7 * time.Second},
	}, true)
	require.NoError(t, err)
	require.Equal(t, "postgres://h/new?application_name=%41&connect_timeout=7", cfg.ConnString())
}

// TestGetPoolConfig_RewriteKeepsHost checks that an "@" in a param isn't read as the
// end of the userinfo after another param is removed.
func TestGetPoolConfig_RewriteKeepsHost(t *testing.T) {
	// Otherwise pgx can use the developer's login for a location with none.
	t.Setenv("PGUSER", "envuser")
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGPASSFILE", filepath.Join(tu.TempDir(t), "pgpass"))
	t.Setenv("PGPORT", "")

	for _, tc := range []struct {
		loc, catalog, user, password, host string
		tools                              bool
		only                               []string // the timeouts to test, or all if it's empty
	}{
		{
			loc:     "postgres://localhost?dbname=sakila&search_path=a/b&user=alice@corp",
			catalog: "sakila", user: "alice@corp", host: "localhost", tools: true,
		},
		{
			loc:     "postgres://h?dbname=d&search_path=/tmp&user=u&password=p@ss",
			catalog: "d", user: "u", password: "p@ss", host: "h", tools: true,
		},
		{
			loc:     "postgres://h:5432?dbname=d&search_path=/tmp&user=u&password=p@ss",
			catalog: "d", user: "u", password: "p@ss", host: "h", tools: true,
		},
		{
			loc:     "postgres://h:5432/d?search_path=/tmp&user=u&password=p@ss",
			catalog: "d", user: "u", password: "p@ss", host: "h", tools: true,
		},
		{
			loc:     "postgres://localhost:5432?user=alice&password=p@ss",
			catalog: "x", user: "alice", password: "p@ss", host: "localhost",
		},
		{
			loc:     "postgres://localhost?user=alice&password=p@ss",
			catalog: "x", user: "alice", password: "p@ss", host: "localhost",
		},
		{
			// Without an override, pgx reads "d" as the database, and "ss" as the host.
			loc:     "postgres://localhost:5432?user=alice&password=p@ss/d",
			catalog: "d", user: "alice", password: "p@ss/d", host: "localhost", only: []string{"10s"},
		},
		{
			// Without an override, pgx doesn't read the timeout, so a timeout of zero has to
			// replace it.
			loc:     "postgres://localhost?user=alice&password=p@ss&connect_timeout=5",
			catalog: "x", user: "alice", password: "p@ss", host: "localhost", only: []string{"0s", "10s"},
		},
		{
			// To pgx, "options" is a param, though ClassifyParam doesn't list it.
			loc:     "postgres://localhost?options=-cb%3D1@x",
			catalog: "x", user: "envuser", host: "localhost",
		},
		{
			loc:     "postgres://localhost?custom.x=a@b&user=alice&password=pw",
			catalog: "x", user: "alice", password: "pw", host: "localhost",
		},
		{
			loc:     "postgres://localhost?user=alice&&password=p@ss&",
			catalog: "x", user: "alice", password: "p@ss", host: "localhost",
		},
		{
			loc:     "postgres://[::1]:5432?user=alice&password=p@ss",
			catalog: "x", user: "alice", password: "p@ss", host: "::1",
		},
		{
			loc:     "postgres://localhost:5432?custom.x=1&user=alice&password=p@ss/w",
			catalog: "x", user: "alice", password: "p@ss/w", host: "localhost",
		},
	} {
		for name, timeout := range map[string]time.Duration{"none": 0, "0s": 0, "10s": 10 * time.Second} {
			if len(tc.only) > 0 && !slices.Contains(tc.only, name) {
				continue
			}
			t.Run(tc.loc+"/"+name, func(t *testing.T) {
				includeConnTimeout := name != "none"
				src := &source.Source{
					Location: location.ParseLiteral(drivertype.Pg, tc.loc),
					Catalog:  tc.catalog,
					Options:  options.Options{driver.OptConnOpenTimeout.Key(): timeout},
				}
				check := func(cfg *pgconn.Config) {
					t.Helper()
					require.Equal(t, tc.user, cfg.User)
					require.Equal(t, tc.password, cfg.Password)
					require.Equal(t, tc.host, cfg.Host)
					require.Equal(t, uint16(5432), cfg.Port)
					require.Equal(t, tc.catalog, cfg.Database)
					require.Equal(t, timeout, cfg.ConnectTimeout)
					require.NotContains(t, cfg.RuntimeParams, "search_path")
				}

				poolCfg, err := getPoolConfig(src, includeConnTimeout)
				require.NoError(t, err)
				check(&poolCfg.ConnConfig.Config)
				if !tc.tools || !includeConnTimeout {
					return
				}

				for _, newCmd := range []func() (*execz.Cmd, error){
					func() (*execz.Cmd, error) { return DumpCatalogCmd(src, &ToolParams{}) },
					func() (*execz.Cmd, error) { return RestoreCatalogCmd(src, &ToolParams{}) },
					func() (*execz.Cmd, error) { return ExecCmd(src, &ExecToolParams{}) },
				} {
					cmd, err := newCmd()
					require.NoError(t, err)
					cfg, err := pgconn.ParseConfig(cmd.Args[slices.Index(cmd.Args, "-d")+1])
					require.NoError(t, err)
					check(cfg)
				}
			})
		}
	}
}

// TestGetPoolConfig_KeywordString checks that a keyword string still works if
// nothing in it has to change, and is an error otherwise.
func TestGetPoolConfig_KeywordString(t *testing.T) {
	for _, loc := range []string{
		"host=h user=alice password=p@ss dbname=sakila",
		"host=h user=alice password=p@ss dbname=sakila application_name=postgres://x",
		"host=h user=alice password=a://b?c dbname=sakila",
		"host=h user=alice password=a://b?c&&e dbname=sakila",
	} {
		src := &source.Source{Location: location.ParseLiteral(drivertype.Pg, loc), Catalog: "sakila"}
		cfg, err := getPoolConfig(src, false)
		require.NoError(t, err, loc)
		require.Equal(t, loc, cfg.ConnString())

		_, err = getPoolConfig(src, true) // Sets the timeout.
		require.EqualError(t, err, "invalid PostgreSQL connection string", loc)

		// The commands of "sq db" pass true. If there's no timeout, nothing changes.
		src.Options = options.Options{driver.OptConnOpenTimeout.Key(): time.Duration(0)}
		cfg, err = getPoolConfig(src, true)
		require.NoError(t, err, loc)
		require.Equal(t, loc, cfg.ConnString())

		src.Catalog = "other"
		for _, includeConnTimeout := range []bool{false, true} {
			_, err = getPoolConfig(src, includeConnTimeout)
			require.EqualError(t, err, "invalid PostgreSQL connection string", loc)
		}
	}
}

// TestGetPoolConfig_RewriteRawAt checks URLs that have an "@" that isn't encoded, in a
// param or in the password. Without an override, the last two don't connect.
func TestGetPoolConfig_RewriteRawAt(t *testing.T) {
	for _, tc := range []struct{ loc, user, password, host string }{
		{"postgres://h:1/d?user=u&password=p&application_name=@", "u", "p", "h"},
		{"postgres://alice:p@%2Fab@localhost/d", "alice", "p@/ab", "localhost"},
		{"postgres://u:a@b@h:1/d", "u", "a@b", "h"},
	} {
		for _, override := range []struct {
			catalog string
			timeout bool
		}{{"x", false}, {"", true}, {"x", true}} {
			src := &source.Source{Location: location.ParseLiteral(drivertype.Pg, tc.loc), Catalog: override.catalog}
			cfg, err := getPoolConfig(src, override.timeout)
			require.NoError(t, err)
			require.Equal(t, tc.user, cfg.ConnConfig.User)
			require.Equal(t, tc.password, cfg.ConnConfig.Password)
			require.Equal(t, tc.host, cfg.ConnConfig.Host)
			require.Equal(t, cmp.Or(override.catalog, "d"), cfg.ConnConfig.Database)
		}
	}
}

// TestGetPoolConfig_DatabaseWithAt checks that a URL whose database has an "@" still
// connects, though it's masked in full.
func TestGetPoolConfig_DatabaseWithAt(t *testing.T) {
	const loc = "postgres://h1,h2/my@db?user=alice&password=p@ss"
	for _, tc := range []struct {
		catalog            string
		includeConnTimeout bool
		want               string
	}{
		{"", false, loc},
		{"x", false, "postgres://h1,h2/x?user=alice&password=p@ss"},
		{"my@db", false, loc},
		{"", true, loc + "&connect_timeout=7"},
		{"x", true, "postgres://h1,h2/x?user=alice&password=p@ss&connect_timeout=7"},
	} {
		cfg, err := getPoolConfig(&source.Source{
			Location: location.ParseLiteral(drivertype.Pg, loc),
			Catalog:  tc.catalog,
			Options:  options.Options{driver.OptConnOpenTimeout.Key(): 7 * time.Second},
		}, tc.includeConnTimeout)
		require.NoError(t, err, tc.want)
		require.Equal(t, tc.want, cfg.ConnString())
		require.Equal(t, "alice", cfg.ConnConfig.User)
		require.Equal(t, "p@ss", cfg.ConnConfig.Password)
		require.Equal(t, "h1", cfg.ConnConfig.Host)
		require.Equal(t, cmp.Or(tc.catalog, "my@db"), cfg.ConnConfig.Database)
	}
}

// TestGetPoolConfig_RewriteAmbiguousText checks the text that sq gives to pgx for an
// ambiguous URL whose search_path is removed. The other params keep their text.
func TestGetPoolConfig_RewriteAmbiguousText(t *testing.T) {
	const loc = "postgres://h:1/d?user=a@b& o%70tions =-csearch_path%3Da%20-cb.c%3D1+2%20-cd.e%3D3&application_name=%41"
	for _, catalog := range []string{"d", "x"} {
		cfg, err := getPoolConfig(&source.Source{
			Location: location.ParseLiteral(drivertype.Pg, loc), Catalog: catalog,
		}, false)
		require.NoError(t, err)
		require.Equal(t, "postgres://h:1/"+catalog+
			"?user=a@b& o%70tions =-cb.c%3D1%2B2%20-cd.e%3D3&application_name=%41", cfg.ConnString())
		require.Equal(t, "-cb.c=1+2 -cd.e=3", cfg.ConnConfig.RuntimeParams["options"])
	}
}
