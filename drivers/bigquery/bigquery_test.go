package bigquery

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// newTestDriver returns a driver whose connections use f. If f is nil, the
// driver must not connect.
func newTestDriver(f *fakeBQ) *driveri {
	d := &driveri{log: slog.New(slog.DiscardHandler)}
	if f != nil {
		d.clientOpts = f.clientOpts()
	}
	return d
}

// testSource returns the source that testConfig describes.
func testSource() *source.Source {
	return &source.Source{Handle: "@bq", Type: Type, Location: "bigquery://proj/ds?billing_project=bill"}
}

func TestProvider(t *testing.T) {
	p := &Provider{Log: slog.New(slog.DiscardHandler)}
	drvr, err := p.DriverFor(drivertype.BigQuery)
	require.NoError(t, err)
	require.Equal(t, drivertype.BigQuery, drvr.DriverMetadata().Type)
	require.True(t, drvr.DriverMetadata().IsSQL)

	_, err = p.DriverFor(drivertype.Pg)
	require.Error(t, err)
}

func TestDialect(t *testing.T) {
	d := newTestDriver(nil).Dialect()
	require.Equal(t, drivertype.BigQuery, d.Type)
	require.Equal(t, kind.DecimalRange{IntegerDigits: 38, FractionalDigits: 38}, d.IngestDecimal)
	require.Equal(t, 10000, d.MaxBatchValues)
	require.Equal(t, jointype.All(), d.Joins)
	require.Equal(t, dialect.TxNone, d.TxSupport)
	require.True(t, d.Catalog)
	require.True(t, d.CatalogConnect)

	require.Equal(t, "(?, ?), (?, ?), (?, ?)", d.Placeholders(2, 3))
	require.Equal(t, "(?)", d.Placeholders(1, 1))
	require.Equal(t, "`my tbl`", d.Enquote("my tbl"))
	require.Equal(t, enquote("sum(.x)"), d.Enquote("sum(.x)"))

	// The default would run a script as an exec.
	mode, err := d.ExecModeFor("BEGIN TRANSACTION; COMMIT TRANSACTION; SELECT 7")
	require.NoError(t, err)
	require.Equal(t, dialect.ExecModeQuery, mode)

	require.Equal(t, ast.FuncAggregate, d.ClassifyFunc("countif", 1))
	require.Equal(t, ast.FuncWindow, d.ClassifyFunc("percentile_cont", 2))
	require.Equal(t, ast.FuncWindow, d.ClassifyFunc("st_clusterdbscan", 3))
	require.Equal(t, ast.FuncWindow, d.ClassifyFunc("first_value", 1))
	require.Equal(t, ast.FuncScalar, d.ClassifyFunc("farm_fingerprint", 1))

	require.True(t, d.StableRead.OrderByColumns)
	require.True(t, d.StableRead.Unsortable("JSON"))
	require.Equal(t, "STRING", d.StableRead.SortType("STRING(10)"))
}

func TestUnsortableType(t *testing.T) {
	for _, typ := range []string{
		"JSON", "GEOGRAPHY", "ARRAY<INT64>", "ARRAY<STRUCT<x INT64>>", "STRUCT<x INT64>", "STRUCT<>",
	} {
		require.True(t, unsortableType(typ), typ)
	}
	for _, typ := range []string{
		"INT64", "FLOAT64", "NUMERIC", "NUMERIC(5,2)", "BIGNUMERIC", "BOOL", "STRING", "STRING(10)", "BYTES",
		"DATE", "TIME", "DATETIME", "TIMESTAMP", "INTERVAL", "RANGE<DATE>",
	} {
		require.False(t, unsortableType(typ), typ)
	}
}

func TestSortType(t *testing.T) {
	for typ, want := range map[string]string{
		"STRING":          "STRING",
		"STRING(10)":      "STRING",
		"BYTES(16)":       "BYTES",
		"NUMERIC(5,2)":    "NUMERIC",
		"BIGNUMERIC(9,1)": "BIGNUMERIC",
		"RANGE<DATE>":     "RANGE<DATE>",
	} {
		require.Equal(t, want, sortType(typ), typ)
	}
}

func TestOptMaxBytesBilled(t *testing.T) {
	key := OptMaxBytesBilled.Key()
	require.Equal(t, "driver.bigquery.max-bytes-billed", key)
	require.Equal(t, 10737418240, OptMaxBytesBilled.Default())
	for _, tag := range []string{options.TagSource, options.TagSQL, "bigquery"} {
		require.True(t, OptMaxBytesBilled.HasTag(tag), tag)
	}

	for _, val := range []any{0, 1, "20000000000"} {
		_, err := OptMaxBytesBilled.Process(options.Options{key: val})
		require.NoError(t, err)
	}
	_, err := OptMaxBytesBilled.Process(options.Options{key: -1})
	require.ErrorContains(t, err, key)
}

func TestConfigFor(t *testing.T) {
	const loc = "bigquery://proj/ds"
	key := OptMaxBytesBilled.Key()
	d := newTestDriver(nil)

	testCases := []struct {
		name            string
		loc             string
		catalog, schema string
		global, src     options.Options
		want            config
	}{
		{
			name: "default", loc: loc,
			want: config{
				locInfo:        locInfo{Project: "proj", Dataset: "ds", BillingProject: "proj"},
				MaxBytesBilled: 10 << 30,
			},
		},
		{
			name: "params", loc: loc + "?billing_project=bill&credentials_file=/k.json",
			want: config{
				locInfo:        locInfo{Project: "proj", Dataset: "ds", BillingProject: "bill", CredentialsFile: "/k.json"},
				MaxBytesBilled: 10 << 30,
			},
		},
		{
			name: "limit_global", loc: loc, global: options.Options{key: 5},
			want: config{locInfo: locInfo{Project: "proj", Dataset: "ds", BillingProject: "proj"}, MaxBytesBilled: 5},
		},
		{
			name: "limit_source_wins", loc: loc, global: options.Options{key: 5}, src: options.Options{key: 6},
			want: config{locInfo: locInfo{Project: "proj", Dataset: "ds", BillingProject: "proj"}, MaxBytesBilled: 6},
		},
		{
			name: "limit_zero", loc: loc, global: options.Options{key: 5}, src: options.Options{key: 0},
			want: config{locInfo: locInfo{Project: "proj", Dataset: "ds", BillingProject: "proj"}},
		},
		{
			// As from a config file edited by hand.
			name: "limit_negative", loc: loc, src: options.Options{key: -1},
			want: config{
				locInfo:        locInfo{Project: "proj", Dataset: "ds", BillingProject: "proj"},
				MaxBytesBilled: 10 << 30,
			},
		},
		{
			name: "schema", loc: loc, schema: "ds2",
			want: config{
				locInfo:        locInfo{Project: "proj", Dataset: "ds2", BillingProject: "proj"},
				MaxBytesBilled: 10 << 30,
			},
		},
		{
			name: "catalog_and_schema", loc: loc, catalog: "example.com:proj2", schema: "ds2",
			want: config{
				locInfo:        locInfo{Project: "example.com:proj2", Dataset: "ds2", BillingProject: "proj"},
				MaxBytesBilled: 10 << 30,
			},
		},
		{
			name: "catalog", loc: loc + "?billing_project=bill", catalog: "proj2",
			want: config{
				locInfo:        locInfo{Project: "proj2", BillingProject: "bill"},
				MaxBytesBilled: 10 << 30,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := options.NewContext(t.Context(), tc.global)
			src := &source.Source{
				Handle: "@bq", Type: Type, Location: tc.loc, Catalog: tc.catalog, Schema: tc.schema, Options: tc.src,
			}
			tc.want.Handle = "@bq"
			got, err := d.configFor(ctx, src)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	// As from a placeholder, whose value isn't known when the source is added.
	_, err := d.configFor(t.Context(), &source.Source{Handle: "@bq", Type: Type, Location: "bigquery://hunter2"})
	require.ErrorContains(t, err, "@bq")
	require.NotContains(t, err.Error(), "hunter2")
}

func TestValidateSource(t *testing.T) {
	d := newTestDriver(nil)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	cwd, err := os.Getwd()
	require.NoError(t, err)

	const base = "bigquery://p/d?credentials_file="
	testCases := []struct{ name, loc, want string }{
		{"no_file", "bigquery://p/d", "bigquery://p/d"},
		{"home", base + "~/k.json", base + encodeParam(filepath.Join(home, "k.json"))},
		{"relative", base + "k.json", base + encodeParam(filepath.Join(cwd, "k.json"))},
		{"file_placeholder", base + "${env:BQ_CREDS}", base + "${env:BQ_CREDS}"},
		{"whole_location", "${keyring:abc}", "${keyring:abc}"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			src := &source.Source{Handle: "@bq", Type: Type, Location: tc.loc}
			got, err := d.ValidateSource(src)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.Location)
			require.Equal(t, "@bq", got.Handle)
			require.Equal(t, tc.loc, src.Location, "the original source must not change")
		})
	}

	for _, loc := range []string{
		"bigquery://p",
		"bigquery://p/d?location=US",
		"${env:A}${env:B}",
		"${env:A}/d",
		"${env:A",
	} {
		_, err = d.ValidateSource(&source.Source{Handle: "@bq", Type: Type, Location: loc})
		require.Error(t, err, loc)
	}

	_, err = d.ValidateSource(&source.Source{Handle: "@bq", Type: drivertype.Pg, Location: "bigquery://p/d"})
	require.Error(t, err)
}

// TestValidateSource_NoHome checks that the home directory is needed only for a
// path that starts with "~".
func TestValidateSource_NoHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "") // For Windows.
	d := newTestDriver(nil)

	for _, loc := range []string{"bigquery://p/d", "bigquery://p/d?credentials_file=k.json"} {
		_, err := d.ValidateSource(&source.Source{Handle: "@bq", Type: Type, Location: loc})
		require.NoError(t, err, loc)
	}
	_, err := d.ValidateSource(&source.Source{
		Handle: "@bq", Type: Type, Location: "bigquery://p/d?credentials_file=~/k.json",
	})
	require.Error(t, err)
}

func TestDBSemver(t *testing.T) {
	f := newFakeBQ(t)
	db, _ := openFake(t, f, testConfig())
	got, err := newTestDriver(f).DBSemver(t.Context(), db)
	require.ErrorIs(t, err, errors.ErrUnsupported)
	require.Empty(t, got)
	require.Empty(t, f.requests())
}

func TestOpen(t *testing.T) {
	f := newFakeBQ(t)
	src := testSource()
	src.Options = options.Options{OptMaxBytesBilled.Key(): 42}
	f.handle(routeQuery, func(*fakeReq) fakeResp {
		return queryResult("job1", schemaOf(col("x", "INTEGER")), "", rawRowOf("7"))
	})

	grip, err := newTestDriver(f).Open(t.Context(), src, driver.ModeReadOnly)
	require.NoError(t, err)
	require.Same(t, src, grip.Source())
	require.Equal(t, Type, grip.SQLDriver().DriverMetadata().Type)
	_, err = grip.DBSemver(t.Context())
	require.Error(t, err)

	db, err := grip.DB(t.Context())
	require.NoError(t, err)
	var x int
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT 7").Scan(&x))
	require.Equal(t, 7, x)

	var req bq.QueryRequest
	f.requests(routeQuery)[0].decode(t, &req)
	require.EqualValues(t, 42, req.MaximumBytesBilled)

	require.NoError(t, grip.Close())
	require.NoError(t, grip.Close())
	require.Error(t, db.PingContext(t.Context()))
}

// TestOpen_MissingDatasetIsNotAnError checks that a source with a missing
// dataset opens, since sq opens it before it checks that the schema exists.
func TestOpen_MissingDatasetIsNotAnError(t *testing.T) {
	f := newFakeBQ(t)
	f.handle(routeDatasetGet, func(*fakeReq) fakeResp {
		return respErr(http.StatusNotFound, "notFound", "Not found: Dataset proj:nope")
	})
	src := testSource()
	src.Schema = "nope"
	d := newTestDriver(f)
	grip, err := d.Open(t.Context(), src, driver.ModeReadOnly)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, grip.Close()) })

	db, err := grip.DB(t.Context())
	require.NoError(t, err)
	exists, err := d.SchemaExists(t.Context(), db, "nope")
	require.NoError(t, err)
	require.False(t, exists)
}

func TestPing(t *testing.T) {
	f := newFakeBQ(t)
	require.NoError(t, newTestDriver(f).Ping(t.Context(), testSource(), driver.ModeReadOnly))
	require.Equal(t, f.requests(routeDatasetGet), f.requests(), "ping must be free")
}

func TestPing_MissingDataset(t *testing.T) {
	f := newFakeBQ(t)
	f.handle(routeDatasetGet, func(*fakeReq) fakeResp {
		return respErr(http.StatusNotFound, "notFound", "Not found: Dataset proj:ds")
	})
	err := newTestDriver(f).Ping(t.Context(), testSource(), driver.ModeReadOnly)
	var notExist *driver.NotExistError
	require.ErrorAs(t, err, &notExist)
	require.ErrorContains(t, err, "@bq")
	require.ErrorContains(t, err, "Not found: Dataset proj:ds")
}

// TestPing_NoDataset checks a source whose catalog is overridden without a
// schema, so that it has no dataset.
func TestPing_NoDataset(t *testing.T) {
	f := newFakeBQ(t)
	src := testSource()
	src.Catalog = "proj2"

	f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
	require.NoError(t, newTestDriver(f).Ping(t.Context(), src, driver.ModeReadOnly))

	f.handle(routeDatasets, func(*fakeReq) fakeResp {
		return respErr(http.StatusNotFound, "notFound", "Not found: Project proj2")
	})
	err := newTestDriver(f).Ping(t.Context(), src, driver.ModeReadOnly)
	require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
	require.EqualError(t, err, "ping @bq: bigquery: Not found: Project proj2")
	require.Equal(t, f.requests(routeDatasets), f.requests(), "ping must be free")
}

func TestPing_Error(t *testing.T) {
	f := newFakeBQ(t)
	f.handle(routeDatasetGet, func(*fakeReq) fakeResp {
		return respErr(http.StatusForbidden, "accessDenied", "Access Denied")
	})
	err := newTestDriver(f).Ping(t.Context(), testSource(), driver.ModeReadOnly)
	require.ErrorContains(t, err, "Access Denied")
	require.False(t, errz.Has[*driver.NotExistError](err))
}

func TestExists(t *testing.T) {
	f := newFakeBQ(t)
	code, reason := 0, ""
	respond := func(body any) fakeHandler {
		return func(*fakeReq) fakeResp {
			if code != 0 {
				return respErr(code, reason, "server says no")
			}
			return respOK(body)
		}
	}
	f.handle(routeDatasets, respond(&bq.DatasetList{}))
	cfg := testConfig()
	cfg.Project = "other"
	db, _ := openFake(t, f, cfg)
	require.NoError(t, db.PingContext(t.Context())) // Opens the connector.
	f.handle(routeDatasetGet, respond(&bq.Dataset{Location: "US"}))
	d := newTestDriver(f)

	testCases := []struct {
		name        string
		reason      string
		code        int
		wantSchema  bool
		schemaErr   bool
		wantCatalog bool
		catalogErr  bool
	}{
		{name: "found", wantSchema: true, wantCatalog: true},
		{name: "not_found", code: http.StatusNotFound, reason: "notFound"},
		// Such as a name that's too short to be a project ID.
		{name: "invalid", code: http.StatusBadRequest, reason: "invalid", schemaErr: true},
		{
			name: "bad_request", code: http.StatusBadRequest, reason: "badRequest",
			schemaErr: true, catalogErr: true,
		},
		// A user can have access to a dataset, but not to its project's list.
		{
			name: "access_denied", code: http.StatusForbidden, reason: "accessDenied",
			schemaErr: true, wantCatalog: true,
		},
		// Such as when the API is disabled. That says nothing about the project.
		{
			name: "forbidden", code: http.StatusForbidden, reason: "accessNotConfigured",
			schemaErr: true, catalogErr: true,
		},
		{
			name: "unauthorized", code: http.StatusUnauthorized, reason: "authError",
			schemaErr: true, catalogErr: true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			code, reason = tc.code, tc.reason

			got, err := d.SchemaExists(t.Context(), db, "ds2")
			require.Equal(t, tc.schemaErr, err != nil, "%v", err)
			require.Equal(t, tc.wantSchema, got)
			reqs := f.requests(routeDatasetGet)
			require.Contains(t, reqs[len(reqs)-1].Path, "projects/other/datasets/ds2")

			got, err = d.CatalogExists(t.Context(), db, "proj2")
			require.Equal(t, tc.catalogErr, err != nil, "%v", err)
			require.Equal(t, tc.wantCatalog, got)
			reqs = f.requests(routeDatasets)
			require.Contains(t, reqs[len(reqs)-1].Path, "projects/proj2/datasets")
			require.Equal(t, "1", reqs[len(reqs)-1].Query.Get("maxResults"))
		})
	}

	n := len(f.requests())
	exists, err := d.SchemaExists(t.Context(), db, "")
	require.NoError(t, err)
	require.False(t, exists)
	exists, err = d.CatalogExists(t.Context(), db, "")
	require.NoError(t, err)
	require.False(t, exists)
	require.Len(t, f.requests(), n)
}

func TestCurrent(t *testing.T) {
	f := newFakeBQ(t)
	db, _ := openFake(t, f, testConfig())
	d := newTestDriver(f)

	got, err := d.CurrentSchema(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, "ds", got)
	got, err = d.CurrentCatalog(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, "proj", got)
}

// queryRecords runs a query against a fake that returns row, and returns the
// metadata and record that sq makes of it.
func queryRecords(ctx context.Context, t *testing.T, cols *bq.TableSchema, row *bq.TableRow,
) (record.Meta, record.Record) {
	t.Helper()
	f := newFakeBQ(t)
	f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", cols, "", row) })
	f.handle(routeResults, func(*fakeReq) fakeResp { return resultPage("job1", cols, "", row) })
	db, _ := openFake(t, f, testConfig())

	rows, err := db.QueryContext(ctx, "SELECT 1")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	require.True(t, rows.Next())
	colTypes, err := rows.ColumnTypes()
	require.NoError(t, err)

	meta, newRecord, err := newTestDriver(f).RecordMeta(ctx, colTypes, nil)
	require.NoError(t, err)
	scanRow := meta.NewScanRow()
	require.NoError(t, rows.Scan(scanRow...))
	rec, err := newRecord(scanRow)
	require.NoError(t, err)
	require.False(t, rows.Next())
	require.NoError(t, rows.Err())
	return meta, rec
}

func TestRecordMeta_Kinds(t *testing.T) {
	cols, row, _ := everyType()
	meta, rec := queryRecords(t.Context(), t, cols, row("0-1 0 0:0:0"))

	require.Equal(t, []kind.Kind{
		kind.Int, kind.Float, kind.Decimal, kind.Decimal, kind.Bool,
		kind.Text, kind.Bytes, kind.Date, kind.Time, kind.Datetime,
		kind.Datetime, kind.Text, kind.Text, kind.Text,
		kind.Text, kind.Text, kind.Text,
		kind.Text,
		kind.Text,
	}, meta.Kinds())

	i, err := record.Valid(rec)
	require.NoError(t, err, "column %d", i)

	require.EqualValues(t, 9007199254740993, rec[0])
	require.Equal(t, []byte{0, 255}, rec[6])
	require.Equal(t, time.Date(1, 1, 1, 13, 14, 15, 5e8, time.UTC), rec[8])
	require.Equal(t, time.Date(2024, 1, 1, 13, 14, 15, 5e8, time.UTC), rec[9])
	require.Nil(t, rec[18])

	// Every column can hold NULL, whatever its type.
	nulls := make([]any, len(cols.Fields))
	for i, f := range cols.Fields {
		if f.Mode == "REPEATED" {
			nulls[i] = []any{} // BigQuery returns a NULL array as an empty one.
		}
	}
	_, rec = queryRecords(t.Context(), t, cols, rawRowOf(nulls...))
	for i, f := range cols.Fields {
		if f.Mode == "REPEATED" {
			require.Equal(t, "[]", rec[i])
			continue
		}
		require.Nil(t, rec[i], f.Name)
	}
}

func TestRecordMeta_Names(t *testing.T) {
	ctx, log := logContext(t)
	cols := schemaOf(col(encodeName("sum(.x)"), "NUMERIC"), col("id", "INTEGER"), col("id", "INTEGER"),
		col("new", "FANCY"))
	meta, _ := queryRecords(ctx, t, cols, rawRowOf("1.5", "1", "2", nil))
	require.Equal(t, []string{"sum(.x)", "id", "id_1", "new"}, meta.MungedNames())
	require.Equal(t, kind.Unknown, meta[3].Kind())
	require.Contains(t, log.String(), "FANCY")
}

func TestTableColumnTypes(t *testing.T) {
	f := newFakeBQ(t)
	cols := schemaOf(col("a", "INTEGER"), col("b c", "STRING"))
	f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", cols, "") })
	f.handle(routeResults, func(*fakeReq) fakeResp { return resultPage("job1", cols, "") })
	db, _ := openFake(t, f, testConfig())
	d := newTestDriver(f)

	colTypes, err := d.TableColumnTypes(t.Context(), db, "my tbl", []string{"a", "b c"})
	require.NoError(t, err)
	require.Len(t, colTypes, 2)
	require.Equal(t, "b c", colTypes[1].Name())
	require.Equal(t, "STRING", colTypes[1].DatabaseTypeName())

	_, err = d.TableColumnTypes(t.Context(), db, "my tbl", nil)
	require.NoError(t, err)

	var got []string
	for _, r := range f.requests(routeQuery) {
		var req bq.QueryRequest
		r.decode(t, &req)
		got = append(got, req.Query)
	}
	require.Equal(t, []string{
		"SELECT `a`, `b c` FROM `my tbl` AS `sq_tbl_my tbl` WHERE FALSE",
		"SELECT * FROM `my tbl` AS `sq_tbl_my tbl` WHERE FALSE",
	}, got)
}

// TestUnavailable checks that the write methods, which aren't implemented, say
// so, and make no request.
func TestUnavailable(t *testing.T) {
	f := newFakeBQ(t)
	d := newTestDriver(f)
	db, _ := openFake(t, f, testConfig())
	ctx, tbl := t.Context(), tablefq.From("t")

	for name, fn := range map[string]func() error{
		"PrepareInsertStmt": func() error {
			_, err := d.PrepareInsertStmt(ctx, db, "t", nil, 1)
			return err
		},
		"PrepareUpdateStmt": func() error {
			_, err := d.PrepareUpdateStmt(ctx, db, "t", nil, "")
			return err
		},
		"NewBatchInsert": func() error {
			_, err := d.NewBatchInsert(ctx, "", db, testSource(), "t", nil)
			return err
		},
		"Truncate": func() error {
			_, err := d.Truncate(ctx, testSource(), "t", true)
			return err
		},
		"CopyTable": func() error {
			_, err := d.CopyTable(ctx, db, tbl, tbl, true)
			return err
		},
		"CreateTable":            func() error { return d.CreateTable(ctx, db, &schema.Table{Name: "t"}) },
		"CreateSchema":           func() error { return d.CreateSchema(ctx, db, "s") },
		"DropSchema":             func() error { return d.DropSchema(ctx, db, "s") },
		"AlterTableRename":       func() error { return d.AlterTableRename(ctx, db, "t", "t2") },
		"AlterTableAddColumn":    func() error { return d.AlterTableAddColumn(ctx, db, "t", "c", kind.Int) },
		"AlterTableRenameColumn": func() error { return d.AlterTableRenameColumn(ctx, db, "t", "c", "c2") },
		"AlterTableColumnKinds":  func() error { return d.AlterTableColumnKinds(ctx, db, "t", nil, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			var got *driver.FeatureUnavailableError
			require.ErrorAs(t, fn(), &got)
			require.Equal(t, Type, got.Driver)
		})
	}
	require.Empty(t, f.requests())
}

func TestDropTable(t *testing.T) {
	testCases := []struct {
		name     string
		tbl      tablefq.T
		ifExists bool
		want     string
	}{
		{"table", tablefq.From("t"), false, "DROP TABLE `t`"},
		{"if_exists", tablefq.From("t"), true, "DROP TABLE IF EXISTS `t`"},
		{"schema", tablefq.T{Schema: "ds2", Table: "a b"}, false, "DROP TABLE `ds2`.`a b`"},
		{
			"catalog",
			tablefq.T{Catalog: "proj-2", Schema: "ds2", Table: "t"},
			true,
			"DROP TABLE IF EXISTS `proj-2`.`ds2`.`t`",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			handleExec(t, f, 0)
			db, _ := openFake(t, f, testConfig())
			require.NoError(t, newTestDriver(f).DropTable(t.Context(), db, tc.tbl, tc.ifExists))

			reqs := f.requests(routeInsert)
			require.Len(t, reqs, 1)
			var job bq.Job
			reqs[0].decode(t, &job)
			require.Equal(t, tc.want, job.Configuration.Query.Query)
		})
	}

	t.Run("not_found", func(t *testing.T) {
		f := newFakeBQ(t)
		notFound := &bq.ErrorProto{Reason: "notFound", Message: "Not found: Table proj:ds.t"}
		f.handle(routeInsert, func(r *fakeReq) fakeResp {
			return respOK(queryJob(insertedID(t, r), "DONE", 0, notFound))
		})
		f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(queryJob(r.ID, "DONE", 0, notFound)) })
		db, _ := openFake(t, f, testConfig())
		err := newTestDriver(f).DropTable(t.Context(), db, tablefq.From("t"), false)
		require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
	})
}

// TestDBProperties checks that there are no properties, which isn't an error:
// "sq diff --all" compares them.
func TestDBProperties(t *testing.T) {
	f := newFakeBQ(t)
	db, _ := openFake(t, f, testConfig())
	got, err := newTestDriver(f).DBProperties(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, map[string]any{}, got)
	require.Empty(t, f.requests())
}
