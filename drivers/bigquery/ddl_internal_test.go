package bigquery

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// createdTable returns the table in f's only tables.insert request.
func createdTable(t *testing.T, f *fakeBQ) *bq.Table {
	t.Helper()
	reqs := f.requests(routeTableNew)
	require.Len(t, reqs, 1)
	tbl := &bq.Table{}
	reqs[0].decode(t, tbl)
	return tbl
}

func TestCreateTable(t *testing.T) {
	create := func(t *testing.T, tblDef *schema.Table) *bq.Table {
		t.Helper()
		f := newFakeBQ(t)
		f.handle(routeTableNew, func(*fakeReq) fakeResp { return respOK(&bq.Table{}) })
		db, _ := openFake(t, f, testConfig())
		require.NoError(t, newTestDriver(f).CreateTable(t.Context(), db, tblDef))
		return createdTable(t, f)
	}

	t.Run("kinds", func(t *testing.T) {
		want := []struct {
			typ string
			knd kind.Kind
		}{
			{"INT64", kind.Int},
			{"FLOAT64", kind.Float},
			{"BIGNUMERIC", kind.Decimal},
			{"BOOL", kind.Bool},
			{"STRING", kind.Text},
			{"DATE", kind.Date},
			{"TIME", kind.Time},
			{"DATETIME", kind.Datetime},
			{"BYTES", kind.Bytes},
			{"STRING", kind.UUID},
			{"STRING", kind.Null},
			{"STRING", kind.Unknown},
		}
		tblDef := &schema.Table{Name: "t"}
		for _, w := range want {
			// HasDefault is ignored.
			tblDef.Cols = append(tblDef.Cols, &schema.Column{Name: "c_" + w.knd.String(), Kind: w.knd, HasDefault: true})
		}

		got := create(t, tblDef)
		require.Equal(t, tableRef("t"), got.TableReference)
		require.Zero(t, got.ExpirationTime)
		require.Nil(t, got.TableConstraints)
		require.Len(t, got.Schema.Fields, len(want))
		for i, w := range want {
			require.Equal(t, &bq.TableFieldSchema{Name: tblDef.Cols[i].Name, Type: w.typ}, got.Schema.Fields[i])
		}
	})

	t.Run("names", func(t *testing.T) {
		names := []string{"id", "ID", "Price ($)", "a.b", "a_b", "", encodeName("sum(.x)"), "Größe"}
		tblDef := schema.NewTable("t", names, make([]kind.Kind, len(names)))
		tblDef.PKColName = "Price ($)"
		tblDef.Cols[2].NotNull = true

		got := create(t, tblDef)
		var stored, descriptions, modes []string
		for _, f := range got.Schema.Fields {
			require.False(t, strings.HasPrefix(f.Name, nameMarker), f.Name)
			stored = append(stored, f.Name)
			descriptions = append(descriptions, f.Description)
			modes = append(modes, f.Mode)
		}
		require.Equal(t, []string{"id", "ID_1", "Price ___", "a_b_1", "a_b", "_", "__sumǃ28ǃ2exǃ29", "Größe"}, stored)
		require.Equal(t, []string{"", "ID", "Price ($)", "a.b", "", "", encodeName("sum(.x)"), ""}, descriptions)
		require.Equal(t, []string{"", "", "REQUIRED", "", "", "", "", ""}, modes)
		require.Equal(t, &bq.TableConstraints{PrimaryKey: &bq.TableConstraintsPrimaryKey{Columns: []string{"Price ___"}}},
			got.TableConstraints)
	})

	t.Run("no_pk_column", func(t *testing.T) {
		tblDef := schema.NewTable("t", []string{"a"}, []kind.Kind{kind.Int})
		tblDef.PKColName = "b"
		db, _ := openFake(t, newFakeBQ(t), testConfig()) // It rejects a tables.insert.
		require.ErrorContains(t, newTestDriver(nil).CreateTable(t.Context(), db, tblDef), "{b}")
	})
}

// TestCreateTable_Error checks whether an error says that the table wasn't
// created. If it may have been, "sq --insert" says so.
func TestCreateTable_Error(t *testing.T) {
	exists := respErr(http.StatusConflict, "duplicate", "Already Exists: Table proj:ds.t")
	testCases := []struct {
		name    string
		handler fakeHandler
		want    driver.ExecErrClass
		wantErr string
	}{
		{
			"refused",
			func(*fakeReq) fakeResp { return respErr(http.StatusForbidden, "accessDenied", "Access Denied") },
			driver.ExecErrRejected, "bigquery: Access Denied",
		},
		{
			"exists",
			func(*fakeReq) fakeResp { return exists },
			driver.ExecErrRejected, "bigquery: Already Exists: Table proj:ds.t",
		},
		{
			// The first attempt may have created it.
			"retried",
			func(r *fakeReq) fakeResp {
				if r.N == 1 {
					return respErr(http.StatusServiceUnavailable, "backendError", "later")
				}
				return exists
			},
			driver.ExecErrUnconfirmed, "bigquery: Already Exists: Table proj:ds.t",
		},
		{
			"no_response",
			func(*fakeReq) fakeResp { return fakeResp{drop: true} },
			driver.ExecErrUnconfirmed, "bigquery: request failed: EOF",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.handle(routeTableNew, tc.handler)
			db, _ := openFake(t, f, testConfig())
			tblDef := schema.NewTable("t", []string{"a"}, []kind.Kind{kind.Int})
			err := newTestDriver(f).CreateTable(t.Context(), db, tblDef)
			require.EqualError(t, err, tc.wantErr)
			require.Equal(t, tc.want, classifyExecErr(err, true))
		})
	}

	t.Run("canceled_before", func(t *testing.T) {
		f := newFakeBQ(t)
		_, c := openFake(t, f, testConfig())
		_, err := c.open(t.Context())
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err = createTable(ctx, c.dataset().Table("t"), nil)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, driver.ExecErrLocal, classifyExecErr(err, true))
		require.Empty(t, f.requests(routeTableNew))
	})
}

// copyCases are the four ways to copy a table.
var copyCases = []struct {
	name     string
	typ      string
	copyData bool
}{
	{"table_with_data", "TABLE", true},
	{"view_with_data", "VIEW", true},
	{"table_without_data", "TABLE", false},
	{"view_without_data", "VIEW", false},
}

// newCopyFake returns a server that has the table or view "src", of the given
// type. Any request to create "dest" succeeds, and "dest" then has 200 rows.
func newCopyFake(t *testing.T, typ string) *fakeBQ {
	t.Helper()
	f := newFakeBQ(t)
	src, dest := fakeTable("src", typ), fakeTable("dest", "TABLE")
	src.Schema = schemaOf(col("id", "INTEGER"), col("name", "STRING"))
	src.Schema.Fields[1].Description = "The name"
	dest.NumRows = 200
	f.handleTables(src)

	f.handle(routeInsert, func(r *fakeReq) fakeResp {
		var job bq.Job
		r.decode(t, &job)
		f.handleTables(src, dest)
		if job.Configuration.Copy != nil {
			return respOK(copyJob(job.JobReference.JobId, "RUNNING", nil))
		}
		return respOK(withType(queryJob(job.JobReference.JobId, "RUNNING", 0, nil), "CREATE_TABLE"))
	})
	f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(copyJob(r.ID, "DONE", nil)) })
	f.handle(routeTableNew, func(*fakeReq) fakeResp {
		f.handleTables(src, dest)
		return respOK(dest)
	})
	return f
}

func TestCopyTable(t *testing.T) {
	for _, tc := range copyCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCopyFake(t, tc.typ)
			db, _ := openFake(t, f, testConfig())
			n, err := newTestDriver(f).CopyTable(t.Context(), db, tablefq.From("src"), tablefq.From("dest"), tc.copyData)
			require.NoError(t, err)

			jobs, wantRows := f.insertedJobs(), int64(200)
			switch tc.name {
			case "table_with_data":
				require.Len(t, jobs, 1)
				require.Equal(t, &bq.JobConfiguration{Copy: &bq.JobConfigurationTableCopy{
					SourceTables:     []*bq.TableReference{tableRef("src")},
					DestinationTable: tableRef("dest"),
					WriteDisposition: "WRITE_EMPTY",
				}}, jobs[0])
			case "view_with_data":
				require.Equal(t, []string{"CREATE TABLE `proj`.`ds`.`dest` AS SELECT * FROM `proj`.`ds`.`src`"}, f.statements())
				require.Equal(t, int64(1<<30), jobs[0].Query.MaximumBytesBilled)
			case "table_without_data":
				wantRows = 0
				require.Equal(t, []string{"CREATE TABLE `proj`.`ds`.`dest` LIKE `proj`.`ds`.`src`"}, f.statements())
			case "view_without_data":
				wantRows = 0
				require.Empty(t, jobs)
				got := createdTable(t, f)
				require.Equal(t, tableRef("dest"), got.TableReference)
				require.Empty(t, got.Type)
				require.Nil(t, got.View)
				require.Len(t, got.Schema.Fields, 2)
				require.Equal(t, "name", got.Schema.Fields[1].Name)
				require.Equal(t, "The name", got.Schema.Fields[1].Description)
			}
			require.Equal(t, wantRows, n)
		})
	}

	t.Run("other_dataset", func(t *testing.T) {
		// BigQuery would look for a dataset without a project in the billing
		// project.
		f := newCopyFake(t, "TABLE")
		db, _ := openFake(t, f, testConfig())
		_, err := newTestDriver(f).CopyTable(t.Context(), db,
			tablefq.From("src"), tablefq.T{Schema: "ds2", Table: "dest"}, false)
		require.NoError(t, err)
		require.Equal(t, []string{"CREATE TABLE `proj`.`ds2`.`dest` LIKE `proj`.`ds`.`src`"}, f.statements())
	})
}

// TestCopyTable_DestExists checks that a copy never writes to a table that
// exists, even if that's empty.
func TestCopyTable_DestExists(t *testing.T) {
	for _, tc := range copyCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t) // It rejects any request to write.
			f.handleTables(fakeTable("src", tc.typ), fakeTable("dest", "TABLE"))
			db, _ := openFake(t, f, testConfig())
			_, err := newTestDriver(f).CopyTable(t.Context(), db, tablefq.From("src"), tablefq.From("dest"), tc.copyData)
			require.EqualError(t, err, "bigquery: {dest} already exists")
			require.Len(t, f.requests(), len(f.requests(routeDatasetGet, routeTableGet)))
			reqs := f.requests()
			require.Equal(t, "dest", reqs[len(reqs)-1].ID, "nothing may be sent after the check")
		})
	}
}

func TestCopyTable_Error(t *testing.T) {
	copySrc := func(t *testing.T, f *fakeBQ, dest string) (int64, error) {
		t.Helper()
		db, _ := openFake(t, f, testConfig())
		return newTestDriver(f).CopyTable(t.Context(), db, tablefq.From("src"), tablefq.From(dest), true)
	}

	t.Run("no_source", func(t *testing.T) {
		f := newFakeBQ(t)
		f.handleTables()
		_, err := copySrc(t, f, "dest")
		require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
	})

	t.Run("dest_unknown", func(t *testing.T) {
		// It isn't known whether the destination exists.
		f := newFakeBQ(t)
		f.handle(routeTableGet, func(r *fakeReq) fakeResp {
			if r.ID == "src" {
				return respOK(fakeTable("src", "TABLE"))
			}
			return respErr(http.StatusForbidden, "accessDenied", "Access Denied")
		})
		_, err := copySrc(t, f, "dest")
		require.EqualError(t, err, "bigquery: Access Denied")
	})

	t.Run("invalid_name", func(t *testing.T) {
		// In SQL, it would be an encoded name.
		_, err := copySrc(t, newFakeBQ(t), "a.b")
		require.EqualError(t, err, "bigquery: invalid name {a.b}")
	})

	t.Run("rejected", func(t *testing.T) {
		// The destination appeared after the check.
		f := newCopyFake(t, "TABLE")
		f.handle(routeGet, func(r *fakeReq) fakeResp {
			return respOK(copyJob(r.ID, "DONE", &bq.ErrorProto{Reason: "duplicate", Message: "Already Exists: Table"}))
		})
		_, err := copySrc(t, f, "dest")
		require.EqualError(t, err, "bigquery: Already Exists: Table")
		require.Equal(t, driver.ExecErrRejected, classifyExecErr(err, true))
	})

	t.Run("unconfirmed", func(t *testing.T) {
		f := newCopyFake(t, "TABLE")
		f.handle(routeGet, func(*fakeReq) fakeResp { return respErr(http.StatusForbidden, "accessDenied", "Access Denied") })
		_, err := copySrc(t, f, "dest")
		require.EqualError(t, err, "table {dest} may have been created by this command: bigquery: Access Denied")
		require.Equal(t, driver.ExecErrUnconfirmed, classifyExecErr(err, true))
	})

	t.Run("no_count", func(t *testing.T) {
		// The copy succeeded, so it isn't an error.
		f := newCopyFake(t, "TABLE")
		f.handle(routeGet, func(r *fakeReq) fakeResp {
			f.handle(routeTableGet, func(*fakeReq) fakeResp {
				return respErr(http.StatusForbidden, "accessDenied", "Access Denied")
			})
			return respOK(copyJob(r.ID, "DONE", nil))
		})
		n, err := copySrc(t, f, "dest")
		require.NoError(t, err)
		require.Equal(t, dialect.RowsAffectedUnsupported, n)
	})
}

// TestDDL checks the statement that each method runs.
func TestDDL(t *testing.T) {
	d := newTestDriver(nil)
	testCases := []struct {
		name string
		fn   func(ctx context.Context, db sqlz.DB) error
		want string
	}{
		{
			"DropTable",
			func(ctx context.Context, db sqlz.DB) error { return d.DropTable(ctx, db, tablefq.From("t"), false) },
			"DROP TABLE `proj`.`ds`.`t`",
		},
		{
			"DropTable_if_exists",
			func(ctx context.Context, db sqlz.DB) error { return d.DropTable(ctx, db, tablefq.From("t"), true) },
			"DROP TABLE IF EXISTS `proj`.`ds`.`t`",
		},
		{
			// BigQuery would look for `ds2`.`t` in the billing project.
			"DropTable_schema",
			func(ctx context.Context, db sqlz.DB) error {
				return d.DropTable(ctx, db, tablefq.T{Schema: "ds2", Table: "a b"}, false)
			},
			"DROP TABLE `proj`.`ds2`.`a b`",
		},
		{
			"DropTable_catalog",
			func(ctx context.Context, db sqlz.DB) error {
				return d.DropTable(ctx, db, tablefq.T{Catalog: "proj-2", Schema: "ds2", Table: "t"}, false)
			},
			"DROP TABLE `proj-2`.`ds2`.`t`",
		},
		{
			"CreateSchema",
			func(ctx context.Context, db sqlz.DB) error { return d.CreateSchema(ctx, db, "ds2") },
			"CREATE SCHEMA `proj`.`ds2`",
		},
		{
			"DropSchema",
			func(ctx context.Context, db sqlz.DB) error { return d.DropSchema(ctx, db, "ds2") },
			"DROP SCHEMA `proj`.`ds2` CASCADE",
		},
		{
			"AlterTableRename",
			func(ctx context.Context, db sqlz.DB) error { return d.AlterTableRename(ctx, db, "t", "t 2") },
			"ALTER TABLE `t` RENAME TO `t 2`",
		},
		{
			"AlterTableAddColumn",
			func(ctx context.Context, db sqlz.DB) error {
				return d.AlterTableAddColumn(ctx, db, "t", "c", kind.Decimal)
			},
			"ALTER TABLE `t` ADD COLUMN `c` BIGNUMERIC",
		},
		{
			"AlterTableAddColumn_cleaned",
			func(ctx context.Context, db sqlz.DB) error {
				return d.AlterTableAddColumn(ctx, db, "t", "It's ($)", kind.Text)
			},
			"ALTER TABLE `t` ADD COLUMN `It's ___` STRING OPTIONS (description = 'It\\'s ($)')",
		},
		{
			"AlterTableRenameColumn",
			func(ctx context.Context, db sqlz.DB) error {
				return d.AlterTableRenameColumn(ctx, db, "t", "ID", "a.b")
			},
			"ALTER TABLE `t` RENAME COLUMN `id` TO `a_b`",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.handleTables(fakeTable("t", "TABLE"))
			handleExec(t, f, 0)
			db, _ := openFake(t, f, testConfig())
			require.NoError(t, tc.fn(t.Context(), db))
			require.Equal(t, []string{tc.want}, f.statements())
		})
	}
}

// TestDDL_InvalidName checks that no name can become part of a statement in
// another form: an encoded name would be stored as it is, and one with a dot
// could be another dataset's. A dataset's name has fewer legal characters than a
// table's.
func TestDDL_InvalidName(t *testing.T) {
	f := newFakeBQ(t)
	d := newTestDriver(f)
	db, _ := openFake(t, f, testConfig())
	anyName := []string{"", "a.b", "proj2.ds", "a`b", `a\b`, "a$b", "ds2*", "example.com:ds"}
	for _, name := range anyName {
		require.EqualError(t, d.AlterTableRename(t.Context(), db, "t", name), "bigquery: invalid name {"+name+"}")
	}
	for _, name := range append(anyName, "proj2:ds", "a b", "a-b", "a/b", "größe", "ds2\n") {
		want := "bigquery: invalid dataset name {" + name + "}"
		require.EqualError(t, d.CreateSchema(t.Context(), db, name), want)
		require.EqualError(t, d.DropSchema(t.Context(), db, name), want)
	}
	require.Empty(t, f.requests(routeInsert))
}

// TestDDL_Error checks that a failed statement's error keeps its class.
func TestDDL_Error(t *testing.T) {
	f := newFakeBQ(t)
	notFound := &bq.ErrorProto{Reason: "notFound", Message: "Not found: Table proj:ds.t"}
	f.handle(routeInsert, func(r *fakeReq) fakeResp {
		return respOK(withType(queryJob(insertedID(t, r), "DONE", 0, notFound), "DROP_TABLE"))
	})
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		return respOK(withType(queryJob(r.ID, "DONE", 0, notFound), "DROP_TABLE"))
	})
	db, _ := openFake(t, f, testConfig())
	err := newTestDriver(f).DropTable(t.Context(), db, tablefq.From("t"), false)
	require.True(t, errz.Has[*driver.NotExistError](err), "%v", err)
	require.EqualError(t, err, "bigquery: Not found: Table proj:ds.t")
	require.Equal(t, driver.ExecErrRejected, classifyExecErr(err, true))
}

func TestTruncate(t *testing.T) {
	f := newFakeBQ(t)
	handleExec(t, f, 7)
	n, err := newTestDriver(f).Truncate(t.Context(), testSource(), "a b", true)
	require.NoError(t, err)
	require.Equal(t, int64(7), n)
	require.Equal(t, []string{"TRUNCATE TABLE `a b`"}, f.statements())
}
