package bigquery

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/auth"
	"cloud.google.com/go/bigquery"
	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/option"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

// queryLabelOf returns the sq_query_id label of the latest query, which is a
// jobs.query request, or else a jobs.insert one.
func queryLabelOf(t *testing.T, f *fakeBQ) string {
	t.Helper()
	if jobs := f.insertedJobs(); len(jobs) > 0 {
		label := jobs[len(jobs)-1].Labels[queryLabel]
		require.NotEmpty(t, label)
		return label
	}
	reqs := f.requests(routeQuery)
	require.NotEmpty(t, reqs)
	var req bq.QueryRequest
	reqs[len(reqs)-1].decode(t, &req)
	require.NotEmpty(t, req.Labels[queryLabel])
	return req.Labels[queryLabel]
}

// listed returns an entry of a jobs.list response, for a job with label.
func listed(id, state, label string) *bq.JobListJobs {
	return &bq.JobListJobs{
		JobReference: jobRef(id),
		State:        state,
		Status:       &bq.JobStatus{State: state},
		Configuration: &bq.JobConfiguration{
			Labels: map[string]string{queryLabel: label},
			Query: &bq.JobConfigurationQuery{
				// Google's client fails to parse a job with a NULL parameter.
				QueryParameters: []*bq.QueryParameter{{
					ParameterType:  &bq.QueryParameterType{Type: "INT64"},
					ParameterValue: &bq.QueryParameterValue{},
				}},
			},
		},
	}
}

// scanAll returns the text of every value in rows, and closes rows.
func scanAll(t *testing.T, rows *sql.Rows) [][]string {
	t.Helper()
	cols, err := rows.Columns()
	require.NoError(t, err)
	var got [][]string
	for rows.Next() {
		vals, ptrs := make([]sql.NullString, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		rec := make([]string, len(cols))
		for i, v := range vals {
			rec[i] = v.String
			if !v.Valid {
				rec[i] = "NULL"
			}
		}
		got = append(got, rec)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	return got
}

func TestQuery_SchemaBeforeRows(t *testing.T) {
	num := col("n", "NUMERIC")
	num.Precision, num.Scale = 5, 2
	id := col("id", "INTEGER")
	id.Mode = "REQUIRED"
	schema := schemaOf(id, num, repeated(col("a", "STRING")))

	for _, tc := range []struct {
		name string
		rows []*bq.TableRow
		want [][]string
	}{
		{"one_row", []*bq.TableRow{rawRowOf("1", "1.25", rawArray("x"))}, [][]string{{"1", "1.25", `["x"]`}}},
		{"no_rows", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", schema, "", tc.rows...) })
			// The client asks again for the schema of an empty result.
			f.handle(routeResults, func(*fakeReq) fakeResp { return resultPage("job1", schema, "", tc.rows...) })
			db, _ := openFake(t, f, testConfig())

			rows, err := db.QueryContext(t.Context(), "SELECT 1")
			require.NoError(t, err)
			defer func() { require.NoError(t, rows.Close()) }()

			cols, err := rows.Columns()
			require.NoError(t, err)
			require.Equal(t, []string{"id", "n", "a"}, cols)

			types, err := rows.ColumnTypes()
			require.NoError(t, err)
			var names []string
			var scanTypes []reflect.Type
			for _, ct := range types {
				names = append(names, ct.DatabaseTypeName())
				scanTypes = append(scanTypes, ct.ScanType())
			}
			require.Equal(t, []string{"INT64", "NUMERIC(5,2)", "ARRAY<STRING>"}, names)
			require.Equal(t, []reflect.Type{sqlz.RTypeNullInt64, sqlz.RTypeNullDecimal, sqlz.RTypeNullString}, scanTypes)

			nullable, ok := types[0].Nullable()
			require.True(t, ok)
			require.False(t, nullable)
			nullable, ok = types[1].Nullable()
			require.True(t, ok)
			require.True(t, nullable)

			precision, scale, ok := types[1].DecimalSize()
			require.True(t, ok)
			require.Equal(t, []int64{5, 2}, []int64{precision, scale})
			_, _, ok = types[0].DecimalSize()
			require.False(t, ok)

			require.Equal(t, tc.want, scanAll(t, rows))
		})
	}
}

func TestQuery_Request(t *testing.T) {
	run := func(t *testing.T, cfg config, n int) []bq.QueryRequest {
		t.Helper()
		f := newFakeBQ(t)
		f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
		f.handle(routeQuery, func(*fakeReq) fakeResp {
			return queryResult("job1", schemaOf(col("a", "INTEGER")), "", rawRowOf("1"))
		})
		db, _ := openFake(t, f, cfg)
		got := make([]bq.QueryRequest, n)
		for i := range n {
			rows, err := db.QueryContext(t.Context(), "SELECT 1")
			require.NoError(t, err)
			require.Equal(t, [][]string{{"1"}}, scanAll(t, rows))
			r := f.requests(routeQuery)[i]
			require.Contains(t, r.Path, "projects/proj/")
			require.Regexp(t, `^sq/`, r.Header.Get("User-Agent"))
			r.decode(t, &got[i])
		}
		require.Empty(t, f.canceled())
		require.Empty(t, f.requests(routeInsert), "a small query must use the fast path")
		return got
	}

	reqs := run(t, testConfig(), 2)
	require.Equal(t, "SELECT 1", reqs[0].Query)
	require.Equal(t, int64(1<<30), reqs[0].MaximumBytesBilled)
	require.Equal(t, "proj", reqs[0].DefaultDataset.ProjectId)
	require.Equal(t, "ds", reqs[0].DefaultDataset.DatasetId)
	require.NotNil(t, reqs[0].UseLegacySql)
	require.False(t, *reqs[0].UseLegacySql)
	require.NotEmpty(t, reqs[0].Labels["sq_query_id"])
	require.NotEqual(t, reqs[0].Labels["sq_query_id"], reqs[1].Labels["sq_query_id"])

	cfg := testConfig()
	cfg.MaxBytesBilled = 0
	cfg.Dataset = ""
	req := run(t, cfg, 1)[0]
	require.Zero(t, req.MaximumBytesBilled)
	require.Nil(t, req.DefaultDataset)
}

// TestDatasetProject checks which project BigQuery looks in for a dataset that
// a statement names without one. By default, it's the billing project.
func TestDatasetProject(t *testing.T) {
	const loc = "bigquery://proj/ds"
	differs := []*bq.ConnectionProperty{{Key: "dataset_project_id", Value: "proj"}}

	for _, tc := range []struct {
		name, loc, catalog, schema string
		want                       []*bq.ConnectionProperty
	}{
		{name: "same", loc: loc},
		{name: "same_explicit", loc: loc + "?billing_project=proj"},
		{name: "same_schema", loc: loc, schema: "ds2"},
		{name: "differs", loc: loc + "?billing_project=bill", want: differs},
		{name: "differs_schema", loc: loc + "?billing_project=bill", schema: "ds2", want: differs},
		{name: "differs_catalog", loc: "bigquery://bill/ds", catalog: "proj", schema: "ds2", want: differs},
		{name: "differs_no_dataset", loc: "bigquery://bill/ds", catalog: "proj", want: differs},
		{name: "same_catalog", loc: loc + "?billing_project=bill", catalog: "bill", schema: "ds2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			handleExec(t, f, 1)
			f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
			schema := schemaOf(col("a", "INTEGER"))
			f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", schema, "", rawRowOf("1")) })
			f.handle(routeResults, func(r *fakeReq) fakeResp { return resultPage(r.ID, schema, "", rawRowOf("1")) })

			src := &source.Source{
				Handle: "@bq", Location: location.Parse(Type, tc.loc), Catalog: tc.catalog, Schema: tc.schema,
			}
			cfg, err := newTestDriver(f).configFor(t.Context(), src)
			require.NoError(t, err)
			db, _ := openFake(t, f, cfg)

			rows, err := db.QueryContext(t.Context(), "SELECT a FROM ds2.t")
			require.NoError(t, err)
			require.Equal(t, [][]string{{"1"}}, scanAll(t, rows))
			_, err = db.ExecContext(t.Context(), "DELETE FROM ds2.t WHERE TRUE")
			require.NoError(t, err)

			got := map[string][]*bq.ConnectionProperty{}
			for _, r := range f.requests(routeQuery) {
				var req bq.QueryRequest
				r.decode(t, &req)
				got[req.Query] = req.ConnectionProperties
			}
			for _, job := range f.insertedJobs() {
				got[job.Query.Query] = job.Query.ConnectionProperties
			}
			require.Equal(t, map[string][]*bq.ConnectionProperty{
				"SELECT a FROM ds2.t": tc.want, "DELETE FROM ds2.t WHERE TRUE": tc.want,
			}, got)
		})
	}
}

func TestQuery_NamedParams(t *testing.T) {
	// run returns the params that are sent for query, and the request's body.
	run := func(t *testing.T, cfg config, query string) ([]*bq.QueryParameter, string) {
		t.Helper()
		f := newFakeBQ(t)
		f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
		f.handle(routeQuery, func(*fakeReq) fakeResp {
			return queryResult("job1", schemaOf(col("a", "STRING")), "", rawRowOf("x"))
		})
		db, _ := openFake(t, f, cfg)
		rows, err := db.QueryContext(t.Context(), query)
		require.NoError(t, err)
		scanAll(t, rows)
		var req bq.QueryRequest
		r := f.requests(routeQuery)[0]
		r.decode(t, &req)
		require.Equal(t, query, req.Query)
		require.NotEqual(t, "POSITIONAL", req.ParameterMode)
		return req.QueryParameters, string(r.Body)
	}

	params, _ := run(t, testConfig(), "SELECT @sq_dataset, @sq_project")
	require.Len(t, params, 2)
	for i, want := range []struct{ name, val string }{{"sq_dataset", "ds"}, {"sq_project", "proj"}} {
		require.Equal(t, want.name, params[i].Name)
		require.Equal(t, "STRING", params[i].ParameterType.Type)
		require.Equal(t, want.val, params[i].ParameterValue.Value)
	}

	params, _ = run(t, testConfig(), "SELECT @sq_project, '@sq_dataset'")
	require.Len(t, params, 1)
	require.Equal(t, "sq_project", params[0].Name)

	params, _ = run(t, testConfig(), "SELECT '@sq_dataset'")
	require.Empty(t, params)

	// Without a default dataset, schema() is NULL.
	cfg := testConfig()
	cfg.Dataset = ""
	params, body := run(t, cfg, "SELECT @sq_dataset")
	require.Len(t, params, 1)
	require.Equal(t, "STRING", params[0].ParameterType.Type)
	require.Contains(t, body, `"parameterValue":{"value":null}`)
}

func TestExec_NamedParams(t *testing.T) {
	f := newFakeBQ(t)
	handleExec(t, f, 1)
	db, _ := openFake(t, f, testConfig())

	_, err := db.ExecContext(t.Context(), "INSERT INTO t SELECT @sq_project")
	require.NoError(t, err)
	var job bq.Job
	f.requests(routeInsert)[0].decode(t, &job)
	params := job.Configuration.Query.QueryParameters
	require.Len(t, params, 1)
	require.Equal(t, "sq_project", params[0].Name)
	require.Equal(t, "proj", params[0].ParameterValue.Value)
}

func TestMixedParams(t *testing.T) {
	const query = "SELECT @sq_dataset, ?"
	f := newFakeBQ(t)
	db, _ := openFake(t, f, testConfig())

	_, err := db.QueryContext(t.Context(), query, 1) //nolint:rowserrcheck,sqlclosecheck // There are no rows.
	require.ErrorContains(t, err, "@sq_dataset")

	_, err = db.ExecContext(t.Context(), query, 1)
	require.ErrorContains(t, err, "@sq_dataset")
	// The statement wasn't submitted, so it can't have written anything.
	require.Equal(t, driver.ExecErrLocal, classifyExecErr(err, true))

	require.Empty(t, f.requests(routeQuery, routeInsert))
}

func TestQuery_DecodesNames(t *testing.T) {
	f := newFakeBQ(t)
	names := []string{"ǃǃsumǃ28ǃ2eamountǃ29", "aǃ28", "plain"}
	f.handle(routeQuery, func(*fakeReq) fakeResp {
		return queryResult("job1", schemaOf(col(names[0], "INTEGER"), col(names[1], "INTEGER"), col(names[2], "INTEGER")),
			"", rawRowOf("1", "2", "3"))
	})
	db, _ := openFake(t, f, testConfig())
	rows, err := db.QueryContext(t.Context(), "SELECT 1")
	require.NoError(t, err)
	cols, err := rows.Columns()
	require.NoError(t, err)
	require.Equal(t, []string{"sum(.amount)", "aǃ28", "plain"}, cols)
	require.Equal(t, [][]string{{"1", "2", "3"}}, scanAll(t, rows))

	// So does the warning about an unknown type.
	ctx, logs := logContext(t)
	require.Equal(t, kind.Unknown, kindOf(ctx, &bigquery.FieldSchema{Name: names[0], Type: "NEW_TYPE"}))
	require.Contains(t, logs.String(), "sum(.amount)")

	// An error has the original name too, whether or not the client converts
	// the values.
	_, err = toDriverValue(&bigquery.FieldSchema{Name: names[0], Type: bigquery.IntegerFieldType}, struct{}{})
	require.ErrorContains(t, err, "column {sum(.amount)}")

	schema := schemaOf(col(names[0], "INTEGER"), col("iv", "INTERVAL"))
	row := rawRowOf("x", "0-0 0 0:0:0")
	f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", schema, "", row) })
	f.handle(routeResults, func(*fakeReq) fakeResp { return resultPage("job1", schema, "", row) })
	_, err = db.QueryContext(t.Context(), "SELECT 1") //nolint:rowserrcheck,sqlclosecheck // There are no rows.
	require.ErrorContains(t, err, "column {sum(.amount)}")
}

func TestQuery_CancelBeforeRows(t *testing.T) {
	canceledBy := func(cancel func()) fakeHandler {
		return func(r *fakeReq) fakeResp {
			cancel()
			<-r.Ctx.Done()
			return fakeResp{drop: true}
		}
	}
	// If the job outlives the first request, the client polls.
	incomplete := func(*fakeReq) fakeResp { return respOK(&bq.QueryResponse{JobReference: jobRef("mine")}) }
	inserted := func(*fakeReq) fakeResp { return respOK(queryJob("mine", "RUNNING", 0, nil)) }

	for _, tc := range []struct {
		name  string
		cfg   config
		route string // Of the request that starts the query.
		first fakeHandler
	}{
		{"query", testConfig(), routeQuery, nil},
		{"query_poll", testConfig(), routeQuery, incomplete},
		{"insert", billedConfig(), routeInsert, nil},
		{"insert_poll", billedConfig(), routeInsert, inserted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.first == nil {
				tc.first = canceledBy(cancel)
			}
			f.handle(tc.route, tc.first)
			f.handle(routeResults, canceledBy(cancel))
			f.handle(routeList, func(r *fakeReq) fakeResp {
				require.Contains(t, r.Path, "projects/"+tc.cfg.BillingProject+"/")
				return respOK(&bq.JobList{Jobs: []*bq.JobListJobs{
					listed("other", "RUNNING", "another-label"),
					{JobReference: jobRef("no_config")},
					listed("mine", "RUNNING", queryLabelOf(t, f)),
				}})
			})
			db, _ := openFake(t, f, tc.cfg)

			_, err := db.QueryContext(ctx, "SELECT 1")
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, []string{"mine"}, f.canceled())
			require.Equal(t, "US", f.requests(routeCancel)[0].Query.Get("location"))
		})
	}
}

// TestQuery_StartRetried checks a query with a job ID whose first attempt starts
// the job, but gets a 503. The client tries again, and gets a 409.
func TestQuery_StartRetried(t *testing.T) {
	schema := schemaOf(col("a", "INTEGER"))
	startRetried := func(r *fakeReq) fakeResp {
		if r.N == 1 {
			return respErr(http.StatusServiceUnavailable, "backendError", "try again")
		}
		return respErr(http.StatusConflict, "duplicate", "Already Exists: Job")
	}
	// jobIDs returns the distinct IDs of the jobs that were sent.
	jobIDs := func(t *testing.T, f *fakeBQ) []string {
		t.Helper()
		var ids []string
		for _, r := range f.requests(routeInsert) {
			ids = append(ids, insertedID(t, r))
		}
		require.Len(t, ids, 2)
		return slices.Compact(ids)
	}

	t.Run("recovered", func(t *testing.T) {
		f := newFakeBQ(t)
		f.handle(routeInsert, startRetried)
		f.handle(routeGet, func(r *fakeReq) fakeResp {
			return respOK(withType(queryJob(r.ID, "RUNNING", 0, nil), "SELECT"))
		})
		f.handle(routeResults, func(r *fakeReq) fakeResp { return resultPage(r.ID, schema, "", rawRowOf("1")) })
		db, _ := openFake(t, f, billedConfig())
		ctx, log := logContext(t)

		rows, err := db.QueryContext(ctx, "SELECT 1")
		require.NoError(t, err)
		require.Equal(t, [][]string{{"1"}}, scanAll(t, rows))
		ids := jobIDs(t, f)
		require.Len(t, ids, 1)
		for _, r := range f.requests(routeGet, routeResults) {
			require.Equal(t, ids[0], r.ID)
		}
		require.Empty(t, f.canceled())
		require.Empty(t, log.String())
	})

	for _, route := range []string{routeGet, routeResults} {
		t.Run("cancel_during_"+route, func(t *testing.T) {
			f := newFakeBQ(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.handle(routeInsert, startRetried)
			f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(queryJob(r.ID, "RUNNING", 0, nil)) })
			f.handle(route, func(r *fakeReq) fakeResp {
				cancel()
				<-r.Ctx.Done()
				return fakeResp{drop: true}
			})
			f.handle(routeList, func(*fakeReq) fakeResp {
				return respOK(&bq.JobList{Jobs: []*bq.JobListJobs{
					listed(jobIDs(t, f)[0], "RUNNING", queryLabelOf(t, f)),
				}})
			})
			db, _ := openFake(t, f, billedConfig())

			_, err := db.QueryContext(ctx, "SELECT 1") //nolint:rowserrcheck,sqlclosecheck // There are no rows.
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, jobIDs(t, f), f.canceled())
		})
	}

	t.Run("job_failed", func(t *testing.T) {
		f := newFakeBQ(t)
		f.handle(routeInsert, startRetried)
		f.handle(routeGet, func(r *fakeReq) fakeResp {
			return respOK(queryJob(r.ID, "DONE", 0, &bq.ErrorProto{Reason: "invalidQuery", Message: "division by zero"}))
		})
		f.handle(routeResults, func(*fakeReq) fakeResp {
			return respErr(http.StatusBadRequest, "invalidQuery", "division by zero")
		})
		db, _ := openFake(t, f, billedConfig())
		ctx, log := logContext(t)

		_, err := db.QueryContext(ctx, "SELECT 1/0") //nolint:rowserrcheck,sqlclosecheck // There are no rows.
		require.EqualError(t, err, "bigquery: division by zero")
		require.Len(t, jobIDs(t, f), 1)
		require.Empty(t, log.String())
		require.Empty(t, f.canceled())
	})

	// If the source has no dataset, the client has no location, and finds only
	// jobs in the US and EU.
	t.Run("not_found", func(t *testing.T) {
		f := newFakeBQ(t)
		f.location = "asia-east1"
		f.handle(routeDatasets, func(*fakeReq) fakeResp { return respOK(&bq.DatasetList{}) })
		f.handle(routeInsert, startRetried)
		// The fake server itself gives the 404, because of the location.
		f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(queryJob(r.ID, "RUNNING", 0, nil)) })
		cfg := billedConfig()
		cfg.Dataset = ""
		f.waits.finalState = shortWait
		db, _ := openFake(t, f, cfg)
		ctx, log := logContext(t)

		_, err := db.QueryContext(ctx, "SELECT 1") //nolint:rowserrcheck,sqlclosecheck // There are no rows.
		require.EqualError(t, err, "bigquery: Already Exists: Job")
		require.NotEmpty(t, f.requests(routeGet))
		require.Contains(t, log.String(), "level=WARN")
		require.Contains(t, log.String(), "job_id="+jobIDs(t, f)[0])
		require.Empty(t, f.canceled())
	})
}

// TestQuery_NetworkError checks the warning about a query whose job may still
// be running, because the network failed while sq waited for it.
func TestQuery_NetworkError(t *testing.T) {
	drop := func(*fakeReq) fakeResp { return fakeResp{drop: true} }

	for _, tc := range []struct {
		name      string
		cfg       config
		wantJobID bool
	}{
		{"label", testConfig(), false},
		{"label_and_job_id", billedConfig(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.handle(routeQuery, func(*fakeReq) fakeResp {
				return respOK(&bq.QueryResponse{JobReference: jobRef("job1")})
			})
			f.handle(routeInsert, func(r *fakeReq) fakeResp {
				return respOK(queryJob(insertedID(t, r), "RUNNING", 0, nil))
			})
			f.handle(routeResults, drop)
			db, _ := openFake(t, f, tc.cfg)
			ctx, log := logContext(t)

			_, err := db.QueryContext(ctx, "SELECT 1") //nolint:rowserrcheck,sqlclosecheck // There are no rows.
			require.EqualError(t, err, "bigquery: request failed: EOF")
			require.Contains(t, log.String(), "level=WARN")
			require.Contains(t, log.String(), "may still be running")
			require.Contains(t, log.String(), queryLabel+"="+queryLabelOf(t, f))
			if tc.wantJobID {
				require.Contains(t, log.String(), "job_id="+insertedID(t, f.requests(routeInsert)[0]))
			} else {
				require.NotContains(t, log.String(), "job_id")
			}
			require.Empty(t, f.canceled())
		})
	}
}

// TestQuery_NetworkErrorKinds checks that whatever breaks the connection while sq waits for a
// query, there's a warning that the query may still be running. That includes the failures after
// which sq doesn't try to read again: see isRetryable.
func TestQuery_NetworkErrorKinds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		name string
	}{
		{io.EOF, "dropped"},
		{&tls.CertificateVerificationError{Err: errors.New("wrong name")}, "wrong_certificate"},
		// This is how net/http reports a proxy's refusal.
		{errors.New(http.StatusText(http.StatusProxyAuthRequired)), "proxy_login"},
		{errors.New(http.StatusText(http.StatusForbidden)), "proxy_forbids"},
		{errors.New(http.StatusText(http.StatusBadGateway)), "proxy_fails"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeBQ(t)
			f.handle(routeQuery, func(*fakeReq) fakeResp {
				return respOK(&bq.QueryResponse{JobReference: jobRef("job1")})
			})
			// The query is accepted, and then the connection breaks.
			tr := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/queries/") {
					return nil, tc.err
				}
				return http.DefaultTransport.RoundTrip(req)
			})
			db, _ := openVia(t, f, f.srv.URL, tr)
			ctx, log := logContext(t)

			_, err := db.QueryContext(ctx, "SELECT 1") //nolint:rowserrcheck,sqlclosecheck // There are no rows.
			require.ErrorContains(t, err, "bigquery: request failed: ")
			require.Len(t, f.requests(routeQuery), 1)
			require.Contains(t, log.String(), "may still be running")
			require.Contains(t, log.String(), queryLabel+"="+queryLabelOf(t, f))
		})
	}
}

// roundTripFunc is an http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

// TestQuery_NotSent checks that there's no warning about a query that may still
// be running if it was never sent, because the credentials file can't be read or
// the login is refused.
func TestQuery_NotSent(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"credentials_file", &fs.PathError{Op: "open", Path: "creds.json", Err: fs.ErrNotExist}},
		{"login", &auth.Error{Response: &http.Response{StatusCode: http.StatusBadRequest}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/queries") {
					return nil, tc.err
				}
				return http.DefaultTransport.RoundTrip(r)
			})}
			db := sql.OpenDB(newConnector(testConfig(), option.WithEndpoint(f.srv.URL), option.WithHTTPClient(client)))
			defer func() { require.NoError(t, db.Close()) }()
			ctx, log := logContext(t)

			_, err := db.QueryContext(ctx, "SELECT 1") //nolint:rowserrcheck,sqlclosecheck // There are no rows.
			require.ErrorIs(t, err, tc.err)
			require.Empty(t, log.String())
			require.Empty(t, f.requests(routeQuery))
		})
	}
}

func TestQuery_CancelWhileReading(t *testing.T) {
	schema := schemaOf(col("a", "INTEGER"))
	// open returns the rows of a query whose second page cancels ctx.
	open := func(t *testing.T) (f *fakeBQ, rows *sql.Rows, cancel context.CancelFunc) {
		t.Helper()
		f = newFakeBQ(t)
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		f.handle(routeQuery, func(*fakeReq) fakeResp {
			return queryResult("mine", schema, "page2", rawRowOf("1"), rawRowOf("2"))
		})
		f.handle(routeResults, func(r *fakeReq) fakeResp {
			cancel()
			<-r.Ctx.Done()
			return fakeResp{drop: true}
		})
		db, _ := openFake(t, f, testConfig())
		rows, err := db.QueryContext(ctx, "SELECT 1")
		require.NoError(t, err)
		t.Cleanup(func() { _ = rows.Close() })
		require.True(t, rows.Next())
		require.Empty(t, f.canceled())
		return f, rows, cancel
	}

	t.Run("during_request", func(t *testing.T) {
		f, rows, _ := open(t)
		require.True(t, rows.Next())
		require.False(t, rows.Next())
		require.ErrorIs(t, rows.Err(), context.Canceled)
		_ = rows.Close()
		require.Equal(t, []string{"mine"}, f.canceled())
	})

	t.Run("between_rows", func(t *testing.T) {
		f, rows, cancel := open(t)
		cancel()
		require.Eventually(t, func() bool { return !rows.Next() }, time.Second, time.Millisecond)
		require.ErrorIs(t, rows.Err(), context.Canceled)
		_ = rows.Close()
		require.Equal(t, []string{"mine"}, f.canceled())
	})

	t.Run("then_close", func(t *testing.T) {
		f, rows, cancel := open(t)
		cancel()
		_ = rows.Close()
		require.Equal(t, []string{"mine"}, f.canceled())
	})
}

func TestQuery_NoCancelAfterRead(t *testing.T) {
	f := newFakeBQ(t)
	f.handle(routeQuery, func(*fakeReq) fakeResp {
		return queryResult("job1", schemaOf(col("a", "INTEGER")), "", rawRowOf("1"))
	})
	db, _ := openFake(t, f, testConfig())
	ctx, cancel := context.WithCancel(t.Context())
	rows, err := db.QueryContext(ctx, "SELECT 1")
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1"}}, scanAll(t, rows))
	cancel()
	require.Empty(t, f.canceled())
}

func TestQuery_CancelListing(t *testing.T) {
	f := newFakeBQ(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.handle(routeQuery, func(r *fakeReq) fakeResp {
		cancel()
		<-r.Ctx.Done()
		return fakeResp{drop: true}
	})
	f.handle(routeList, func(r *fakeReq) fakeResp {
		switch {
		case r.N == 1:
			return respErr(http.StatusServiceUnavailable, "backendError", "try again")
		case r.N < 3:
			return respOK(&bq.JobList{Jobs: []*bq.JobListJobs{listed("other", "RUNNING", "x")}})
		case r.Query.Get("pageToken") == "":
			return respOK(&bq.JobList{NextPageToken: "page2"})
		default:
			return respOK(&bq.JobList{Jobs: []*bq.JobListJobs{listed("mine", "PENDING", queryLabelOf(t, f))}})
		}
	})
	db, _ := openFake(t, f, testConfig())

	start := time.Now()
	_, err := db.QueryContext(ctx, "SELECT 1")
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []string{"mine"}, f.canceled())

	for _, r := range f.requests(routeList) {
		require.Empty(t, r.Query["stateFilter"])
		require.Empty(t, r.Query["allUsers"])
		require.Contains(t, r.Path, "projects/proj/")
		var since int64
		_, err = fmt.Sscan(r.Query.Get("minCreationTime"), &since)
		require.NoError(t, err)
		require.WithinRange(t, time.UnixMilli(since), start.Add(-10*time.Minute), start)
	}
}

func TestQuery_CancelFails(t *testing.T) {
	require.Equal(t, 5*time.Second, defaultWaits.findQuery)

	for _, tc := range []struct {
		name      string
		list      fakeHandler
		wantRetry bool
	}{
		{"forbidden", func(*fakeReq) fakeResp { return respErr(http.StatusForbidden, "accessDenied", "no") }, false},
		{"never_listed", func(*fakeReq) fakeResp {
			return respOK(&bq.JobList{Jobs: []*bq.JobListJobs{listed("other", "RUNNING", "x")}})
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			ctx, log := logContext(t)
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			f.handle(routeQuery, func(r *fakeReq) fakeResp {
				cancel()
				<-r.Ctx.Done()
				return fakeResp{drop: true}
			})
			f.handle(routeList, tc.list)
			f.waits.findQuery = time.Second // Enough for a second try.
			db, _ := openFake(t, f, testConfig())

			start := time.Now()
			_, err := db.QueryContext(ctx, "SELECT 1")
			require.ErrorIs(t, err, context.Canceled)
			require.Less(t, time.Since(start), f.waits.findQuery+time.Second)
			require.Empty(t, f.canceled())
			require.Contains(t, log.String(), "level=WARN")
			require.Contains(t, log.String(), queryLabelOf(t, f))
			require.Equal(t, tc.wantRetry, len(f.requests(routeList)) > 1)
		})
	}
}

func TestQuery_Error(t *testing.T) {
	f := newFakeBQ(t)
	f.handle(routeQuery, func(*fakeReq) fakeResp {
		return respErr(http.StatusNotFound, "notFound", "Not found: Table proj:ds.nope")
	})
	db, _ := openFake(t, f, testConfig())
	_, err := db.QueryContext(t.Context(), "SELECT 1")
	var notExist *driver.NotExistError
	require.ErrorAs(t, err, &notExist)
	require.Empty(t, f.canceled())
}

// everyType returns a schema with a column of each type, and a raw row, in
// which iv is each INTERVAL, with its expected text.
func everyType() (schema *bq.TableSchema, row func(iv string) *bq.TableRow, want func(iv string) []string) {
	schema = schemaOf(
		col("i", "INTEGER"), col("f", "FLOAT"), col("n", "NUMERIC"), col("bn", "BIGNUMERIC"), col("b", "BOOLEAN"),
		col("s", "STRING"), col("by", "BYTES"), col("d", "DATE"), col("t", "TIME"), col("dt", "DATETIME"),
		col("ts", "TIMESTAMP"), col("j", "JSON"), col("g", "GEOGRAPHY"), rangeCol("r", "DATE"),
		rangeCol("rts", "TIMESTAMP"), col("iv", "INTERVAL"), repeated(col("ivs", "INTERVAL")),
		col("st", "RECORD", col("iv", "INTERVAL"), repeated(col("ints", "INTEGER")), rangeCol("r", "DATE")),
		col("nul", "STRING"),
	)
	row = func(iv string) *bq.TableRow {
		return rawRowOf("9007199254740993", "1.5", "1.23", "0.12345678901234567890123456789012345678", "true",
			"it's", "AP8=", "2024-01-01", "13:14:15.500000", "2024-01-01T13:14:15.500000",
			"1704114855500000", `{"a":1}`, "POINT(1 2)", "[2024-01-01, UNBOUNDED)",
			"[1704114855.500000, UNBOUNDED)", iv, rawArray(iv, "1-0 0 0:0:0"),
			rawStruct(iv, rawArray("1", "2"), "[UNBOUNDED, 2024-01-01)"), nil)
	}
	want = func(iv string) []string {
		return []string{
			"9007199254740993", "1.5", "1.23", "0.12345678901234567890123456789012345678", "true",
			"it's", "\x00\xff", "2024-01-01T00:00:00Z", "0001-01-01T13:14:15.5Z", "2024-01-01T13:14:15.5Z",
			"2024-01-01T13:14:15.5Z", `{"a":1}`, "POINT(1 2)", "[2024-01-01, UNBOUNDED)",
			"[2024-01-01 13:14:15.500+00, UNBOUNDED)", iv, `["` + iv + `", "1-0 0 0:0:0"]`,
			`{"iv": "` + iv + `", "ints": [1, 2], "r": "[UNBOUNDED, 2024-01-01)"}`, "NULL",
		}
	}
	return schema, row, want
}

func TestQuery_NegativeInterval(t *testing.T) {
	schema, row, want := everyType()
	page1 := []*bq.TableRow{row("-0-1 0 0:0:0"), row("0-0 0 -0:30:0")}
	page2 := []*bq.TableRow{row("-1-2 3 -4:5:6.789"), row("-0-1 -3 -0:0:0.500")}

	f := newFakeBQ(t)
	f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", schema, "page2", page1...) })
	f.handle(routeResults, func(r *fakeReq) fakeResp {
		if r.Query.Get("pageToken") == "page2" {
			return resultPage("job1", schema, "", page2...)
		}
		return resultPage("job1", schema, "page2", page1...)
	})
	db, _ := openFake(t, f, testConfig())

	rows, err := db.QueryContext(t.Context(), "SELECT 1")
	require.NoError(t, err)
	require.Equal(t, [][]string{
		want("-0-1 0 0:0:0"), want("0-0 0 -0:30:0"), want("-1-2 3 -4:5:6.789"), want("-0-1 -3 -0:0:0.500"),
	}, scanAll(t, rows))

	require.Len(t, f.requests(routeQuery), 1)
	require.Len(t, f.requests(routeResults), 2)
	for _, r := range f.requests(routeResults) {
		require.Equal(t, "job1", r.ID)
		require.Equal(t, "US", r.Query.Get("location"))
		require.Equal(t, "true", r.Query.Get("formatOptions.useInt64Timestamp"))
	}
	require.Empty(t, f.canceled())
}

func TestQuery_RangeInStruct(t *testing.T) {
	schema := schemaOf(col("st", "RECORD", rangeCol("r", "DATE")))
	rowsOf := func(vals ...any) (rows []*bq.TableRow) {
		for _, v := range vals {
			rows = append(rows, rawRowOf(rawStruct(v)))
		}
		return rows
	}

	// The client can read a NULL range, so it fails on the first page or a
	// later one, or it knows the schema before it reads any rows.
	for _, tc := range []struct {
		name         string
		page1, page2 []*bq.TableRow
		incomplete   bool
	}{
		{"first_page", rowsOf("[2024-01-01, UNBOUNDED)"), rowsOf(nil), false},
		{"second_page", rowsOf(nil), rowsOf("[2024-01-01, UNBOUNDED)"), false},
		{"polled", rowsOf(nil), rowsOf("[2024-01-01, UNBOUNDED)"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			f.handle(routeQuery, func(*fakeReq) fakeResp {
				if tc.incomplete {
					return respOK(&bq.QueryResponse{JobReference: jobRef("job1")})
				}
				return queryResult("job1", schema, "page2", tc.page1...)
			})
			f.handle(routeResults, func(r *fakeReq) fakeResp {
				if r.Query.Get("pageToken") == "page2" {
					return resultPage("job1", schema, "", tc.page2...)
				}
				return resultPage("job1", schema, "page2", tc.page1...)
			})
			db, _ := openFake(t, f, testConfig())

			rows, err := db.QueryContext(t.Context(), "SELECT 1")
			require.NoError(t, err)
			types, err := rows.ColumnTypes()
			require.NoError(t, err)
			require.Equal(t, "STRUCT<r RANGE<DATE>>", types[0].DatabaseTypeName())

			want := [][]string{{`{"r": null}`}, {`{"r": "[2024-01-01, UNBOUNDED)"}`}}
			if tc.name == "first_page" {
				want[0], want[1] = want[1], want[0]
			}
			require.Equal(t, want, scanAll(t, rows))
			require.Len(t, f.requests(routeQuery), 1)
		})
	}
}

func TestQuery_RawRead_Retry(t *testing.T) {
	schema := schemaOf(col("iv", "INTERVAL"))
	row := rawRowOf("-0-1 0 0:0:0")
	testCases := []struct {
		name  string
		resp  fakeResp
		retry bool
		http2 bool
	}{
		{"503", respErr(http.StatusServiceUnavailable, "x", "server says no"), true, false},
		{"rate_limit", respErr(http.StatusForbidden, "rateLimitExceeded", "server says no"), true, false},
		{"backend_error", respErr(http.StatusBadRequest, "backendError", "server says no"), true, false},
		{"dropped", fakeResp{drop: true}, true, false},
		{"stream_reset", fakeResp{drop: true}, true, true},
		{"access_denied", respErr(http.StatusForbidden, "accessDenied", "server says no"), false, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBQ(t)
			if tc.http2 {
				f.useHTTP2()
			}
			f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", schema, "", row) })
			f.handle(routeResults, func(r *fakeReq) fakeResp {
				if r.N <= 2 {
					return tc.resp
				}
				return resultPage("job1", schema, "", row)
			})
			db, c := openFake(t, f, testConfig())
			rows, err := db.QueryContext(t.Context(), "SELECT 1")
			if !tc.retry {
				require.ErrorContains(t, err, "server says no")
				require.Len(t, f.requests(routeResults), 1)
				return
			}
			require.NoError(t, err)
			require.Equal(t, [][]string{{"-0-1 0 0:0:0"}}, scanAll(t, rows))

			// The retries end, even if the context doesn't.
			f.handle(routeResults, func(*fakeReq) fakeResp { return tc.resp })
			c.waits.retry = shortWait
			start := time.Now()
			_, err = db.QueryContext(t.Context(), "SELECT 1")
			require.Error(t, err)
			require.Less(t, time.Since(start), shortWait+2*time.Second)
		})
	}
}

func TestQuery_RawRead_Cancel(t *testing.T) {
	schema := schemaOf(col("iv", "INTERVAL"))
	// Page 1 is read by QueryContext, and page 2 by Next.
	for _, blockAt := range []int{1, 2} {
		t.Run(map[int]string{1: "first_page", 2: "second_page"}[blockAt], func(t *testing.T) {
			f := newFakeBQ(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.handle(routeQuery, func(*fakeReq) fakeResp {
				return queryResult("mine", schema, "page2", rawRowOf("-0-1 0 0:0:0"))
			})
			f.handle(routeResults, func(r *fakeReq) fakeResp {
				if r.N == blockAt {
					cancel()
					<-r.Ctx.Done()
					return fakeResp{drop: true}
				}
				return resultPage("mine", schema, "page2", rawRowOf("-0-1 0 0:0:0"))
			})
			db, _ := openFake(t, f, testConfig())
			rows, err := db.QueryContext(ctx, "SELECT 1")
			if blockAt == 2 {
				require.NoError(t, err)
				require.True(t, rows.Next())
				require.False(t, rows.Next())
				err = rows.Err()
				_ = rows.Close()
			}
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, []string{"mine"}, f.canceled())
		})
	}
}

func TestQuery_NoRawRead(t *testing.T) {
	f := newFakeBQ(t)
	schema := schemaOf(col("a", "INTEGER"), rangeCol("r", "DATE"), col("st", "RECORD", col("x", "STRING")))
	f.handle(routeQuery, func(*fakeReq) fakeResp {
		return queryResult("job1", schema, "", rawRowOf("1", "[2024-01-01, UNBOUNDED)", rawStruct("a")))
	})
	db, _ := openFake(t, f, testConfig())
	rows, err := db.QueryContext(t.Context(), "SELECT 1")
	require.NoError(t, err)
	require.Equal(t, [][]string{{"1", "[2024-01-01, UNBOUNDED)", `{"x": "a"}`}}, scanAll(t, rows))
	require.Len(t, f.requests(), 2, "expected only datasets.get and jobs.query")
}

func TestQuery_ValueError(t *testing.T) {
	// The client can't parse the value, and neither can the raw read, which
	// isn't tried, since the schema doesn't call for it.
	f := newFakeBQ(t)
	schema := schemaOf(col("a", "INTEGER"))
	f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("job1", schema, "", rawRowOf("x")) })
	f.handle(routeResults, func(*fakeReq) fakeResp { return resultPage("job1", schema, "", rawRowOf("x")) })
	db, _ := openFake(t, f, testConfig())
	_, err := db.QueryContext(t.Context(), "SELECT 1")
	require.ErrorContains(t, err, "invalid syntax")
}

// handleExec sets handlers for a job that's running when it's submitted, and
// done when its status is read, with affected rows.
func handleExec(t *testing.T, f *fakeBQ, affected int64) {
	t.Helper()
	f.handle(routeInsert, func(r *fakeReq) fakeResp {
		return respOK(queryJob(insertedID(t, r), "RUNNING", 0, nil))
	})
	f.handle(routeGet, func(r *fakeReq) fakeResp { return respOK(queryJob(r.ID, "DONE", affected, nil)) })
}

func TestExec_AffectedRows(t *testing.T) {
	f := newFakeBQ(t)
	handleExec(t, f, 3)
	db, _ := openFake(t, f, billedConfig())

	res, err := db.ExecContext(t.Context(), "DELETE FROM a WHERE b = ?", 7)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(3), n)

	reqs := f.requests(routeInsert)
	require.Len(t, reqs, 1)
	var job bq.Job
	reqs[0].decode(t, &job)
	require.NotEmpty(t, job.JobReference.JobId)
	require.Equal(t, "bill", job.JobReference.ProjectId)
	require.Equal(t, "US", job.JobReference.Location)
	q := job.Configuration.Query
	require.Equal(t, "DELETE FROM a WHERE b = ?", q.Query)
	require.Equal(t, int64(1<<30), q.MaximumBytesBilled)
	require.Equal(t, "ds", q.DefaultDataset.DatasetId)
	require.Len(t, q.QueryParameters, 1)
}

func TestExec_Prepared(t *testing.T) {
	f := newFakeBQ(t)
	handleExec(t, f, 1)
	f.handle(routeQuery, func(*fakeReq) fakeResp {
		return queryResult("job1", schemaOf(col("a", "INTEGER")), "", rawRowOf("1"))
	})
	db, _ := openFake(t, f, testConfig())
	stmt, err := db.PrepareContext(t.Context(), "INSERT INTO a VALUES (?)")
	require.NoError(t, err)
	defer func() { require.NoError(t, stmt.Close()) }()
	for i := range 2 {
		n, err := sqlz.ExecAffected(t.Context(), stmtExecer{stmt}, "", i)
		require.NoError(t, err)
		require.Equal(t, int64(1), n)
	}
	reqs := f.requests(routeInsert)
	require.Len(t, reqs, 2)
	require.NotEqual(t, insertedID(t, reqs[0]), insertedID(t, reqs[1]))

	var got int64
	require.NoError(t, stmt.QueryRowContext(t.Context(), 1).Scan(&got))
	require.Equal(t, int64(1), got)
}

// stmtExecer adapts a sql.Stmt to sqlz.Execer. It ignores the query.
type stmtExecer struct{ stmt *sql.Stmt }

// ExecContext implements sqlz.Execer.
func (s stmtExecer) ExecContext(ctx context.Context, _ string, args ...any) (sql.Result, error) {
	return s.stmt.ExecContext(ctx, args...)
}

func TestExec_Cancel(t *testing.T) {
	f := newFakeBQ(t)
	handleExec(t, f, 0)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.handle(routeGet, func(r *fakeReq) fakeResp {
		if r.N == 1 {
			cancel()
			<-r.Ctx.Done()
			return fakeResp{drop: true}
		}
		return respOK(queryJob(r.ID, "DONE", 0, &bq.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled"}))
	})
	db, _ := openFake(t, f, testConfig())

	_, err := db.ExecContext(ctx, "DELETE FROM a WHERE TRUE")
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, driver.ExecErrRejected, classifyExecErr(err, true))
	require.Equal(t, []string{insertedID(t, f.requests(routeInsert)[0])}, f.canceled())
	require.Empty(t, f.requests(routeList), "an exec's job is known, so it needn't be looked for")
}

func TestExec_RetryableJobError(t *testing.T) {
	// Google's client retries these reasons, and every 500, for as long as the
	// context lasts, if it waits for a job by asking for the query's results.
	for _, reason := range []string{"jobInternalError", "internalError", "backendError"} {
		t.Run(reason, func(t *testing.T) {
			f := newFakeBQ(t)
			handleExec(t, f, 0)
			f.handle(routeResults, func(*fakeReq) fakeResp {
				return respErr(http.StatusInternalServerError, reason, "it broke")
			})
			f.handle(routeGet, func(r *fakeReq) fakeResp {
				return respOK(queryJob(r.ID, "DONE", 0, &bq.ErrorProto{Reason: reason, Message: "it broke"}))
			})
			db, _ := openFake(t, f, testConfig())
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			_, err := db.ExecContext(ctx, "DELETE FROM a WHERE TRUE")
			require.NoError(t, ctx.Err(), "exec must not wait for a job that's done")
			require.ErrorContains(t, err, "it broke")
			require.Equal(t, driver.ExecErrRejected, classifyExecErr(err, true))
			require.Empty(t, f.canceled())
		})
	}
}

func TestExec_NeverRan(t *testing.T) {
	// These are BigQuery's answers to an INSERT that it can't run. The job is
	// already done when it's submitted, and has no query statistics.
	for _, e := range []*bq.ErrorProto{
		{Reason: "invalidQuery", Location: "query", Message: "Syntax error: Unexpected end of statement at [1:23]"},
		{Reason: "notFound", Message: "Not found: Dataset proj:nope was not found in location US"},
		{Reason: "accessDenied", Message: "Access Denied: Table proj:ds.a: User does not have permission"},
	} {
		t.Run(e.Reason, func(t *testing.T) {
			failed := func(id string) fakeResp {
				job := queryJob(id, "DONE", 0, e)
				job.Statistics = &bq.JobStatistics{CreationTime: 1, StartTime: 2, EndTime: 2}
				return respOK(job)
			}
			f := newFakeBQ(t)
			f.handle(routeInsert, func(r *fakeReq) fakeResp { return failed(insertedID(t, r)) })
			f.handle(routeGet, func(r *fakeReq) fakeResp { return failed(r.ID) })
			db, _ := openFake(t, f, testConfig())
			ctx, log := logContext(t)
			_, err := db.ExecContext(ctx, "INSERT INTO a VALUES (")
			require.ErrorContains(t, err, e.Message)
			require.Equal(t, driver.ExecErrRejected, classifyExecErr(err, true))
			require.NotContains(t, log.String(), "level=WARN")
		})
	}
}

func TestJobLocation(t *testing.T) {
	// BigQuery finds a job outside the US and EU only by its location.
	const jobLoc = "asia-south1"
	row := rawRowOf("-0-1 0 0:0:0")
	schema := schemaOf(col("iv", "INTERVAL"))

	newDB := func(t *testing.T) (*fakeBQ, *sql.DB) {
		t.Helper()
		f := newFakeBQ(t)
		f.location = jobLoc
		f.handle(routeQuery, func(*fakeReq) fakeResp { return queryResult("mine", schema, "page2", row) })
		handleExec(t, f, 1)
		db, _ := openFake(t, f, testConfig())
		return f, db
	}

	t.Run("exec", func(t *testing.T) {
		_, db := newDB(t)
		_, err := db.ExecContext(t.Context(), "DELETE FROM a WHERE TRUE")
		require.NoError(t, err)
	})

	t.Run("exec_cancel", func(t *testing.T) {
		f, db := newDB(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f.handle(routeGet, func(r *fakeReq) fakeResp {
			if r.N == 1 {
				cancel()
				return respOK(queryJob(r.ID, "RUNNING", 0, nil))
			}
			stopped := &bq.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled"}
			return respOK(queryJob(r.ID, "DONE", 0, stopped))
		})
		_, err := db.ExecContext(ctx, "DELETE FROM a WHERE TRUE")
		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, f.canceled(), 1)
		require.Equal(t, jobLoc, f.requests(routeCancel)[0].Query.Get("location"))
	})

	t.Run("raw_read_and_cancel", func(t *testing.T) {
		f, db := newDB(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f.handle(routeResults, func(r *fakeReq) fakeResp {
			if r.N == 2 {
				cancel()
				<-r.Ctx.Done()
				return fakeResp{drop: true}
			}
			return resultPage("mine", schema, "page2", row)
		})
		rows, err := db.QueryContext(ctx, "SELECT 1")
		require.NoError(t, err)
		require.True(t, rows.Next())
		require.False(t, rows.Next())
		require.ErrorIs(t, rows.Err(), context.Canceled)
		_ = rows.Close()
		require.Equal(t, []string{"mine"}, f.canceled())
		require.Equal(t, jobLoc, f.requests(routeCancel)[0].Query.Get("location"))
	})
}

func TestBeginTx(t *testing.T) {
	db, _ := openFake(t, newFakeBQ(t), testConfig())
	_, err := db.BeginTx(t.Context(), nil)
	require.ErrorIs(t, err, errors.ErrUnsupported)
}
