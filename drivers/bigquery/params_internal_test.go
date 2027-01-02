package bigquery

import (
	"database/sql"
	"encoding/json"
	"math"
	"math/big"
	"testing"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	bq "google.golang.org/api/bigquery/v2"
)

// sentParam runs a query with arg, and returns the parameter that the server
// received.
func sentParam(t *testing.T, arg any) (typ string, value any) {
	t.Helper()
	f := newFakeBQ(t)
	f.handle(routeQuery, func(*fakeReq) fakeResp {
		return queryResult("job1", schemaOf(col("a", "INTEGER")), "", rawRowOf("1"))
	})
	db, _ := openFake(t, f, testConfig())
	var got int64
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT ?", arg).Scan(&got))

	reqs := f.requests(routeQuery)
	require.Len(t, reqs, 1)
	// This isn't a bq.QueryRequest, which can't tell null from a missing value.
	type param struct {
		ParameterValue map[string]any         `json:"parameterValue"`
		ParameterType  *bq.QueryParameterType `json:"parameterType"`
		Name           string                 `json:"name"`
	}
	var body struct {
		QueryParameters []param `json:"queryParameters"`
	}
	reqs[0].decode(t, &body)
	require.Len(t, body.QueryParameters, 1)
	p := body.QueryParameters[0]
	require.Empty(t, p.Name)
	value, ok := p.ParameterValue["value"]
	require.True(t, ok, "the value must be sent, even if null: %s", reqs[0].Body)
	return p.ParameterType.Type, value
}

func TestParamFor(t *testing.T) {
	rat := func(s string) *big.Rat {
		r, ok := new(big.Rat).SetString(s)
		require.True(t, ok)
		return r
	}
	at := time.Date(2024, 1, 2, 3, 4, 5, 678901234, time.FixedZone("", 2*60*60))
	var nilStr *string

	testCases := []struct {
		name     string
		f        *bigquery.FieldSchema
		v        any
		wantType string
		want     any
	}{
		// The type comes from the Go value.
		{"nil", nil, nil, "STRING", nil},
		{"nil_ptr", nil, nilStr, "STRING", nil},
		{"null_string", nil, sql.NullString{}, "STRING", nil},
		{"null_decimal", nil, decimal.NullDecimal{}, "STRING", nil},
		{"nil_bytes", nil, []byte(nil), "STRING", nil},
		{"string", nil, "a'b", "STRING", "a'b"},
		{"empty_string", nil, "", "STRING", ""},
		{"valid_null_string", nil, sql.NullString{String: "a", Valid: true}, "STRING", "a"},
		{"bytes", nil, []byte{0, 255}, "BYTES", "AP8="},
		{"empty_bytes", nil, []byte{}, "BYTES", ""},
		{"int", nil, 7, "INT64", "7"},
		{"max_int64", nil, int64(math.MaxInt64), "INT64", "9223372036854775807"},
		{"bool", nil, false, "BOOL", "false"},
		{"float", nil, 0.1, "FLOAT64", "0.1"},
		{"nan", nil, math.NaN(), "FLOAT64", "NaN"},
		{
			"rat", nil, rat("0.12345678901234567890123456789012345678"),
			"BIGNUMERIC", "0.12345678901234567890123456789012345678",
		},
		{"decimal", nil, decimal.RequireFromString("-1.50"), "BIGNUMERIC", "-1.5"},
		{"time", nil, at, "TIMESTAMP", "2024-01-02 01:04:05.678901+00:00"},
		{"civil_date", nil, civil.DateOf(at), "DATE", "2024-01-02"},
		{"civil_time", nil, civil.TimeOf(at), "TIME", "03:04:05.678901"},
		{"civil_datetime", nil, civil.DateTimeOf(at), "DATETIME", "2024-01-02 03:04:05.678901"},
		{"interval", nil, &bigquery.IntervalValue{Months: -1}, "INTERVAL", "-0-1 0 0:0:0"},

		// The type comes from the column.
		{"numeric", fld(bigquery.NumericFieldType), rat("1.5"), "NUMERIC", "1.5"},
		{
			"numeric_params", sized(fld(bigquery.NumericFieldType), 0, 5, 2), decimal.RequireFromString("1.5"),
			"NUMERIC", "1.5",
		},
		{
			"bignumeric", fld(bigquery.BigNumericFieldType), rat("1e-38"),
			"BIGNUMERIC", "0.00000000000000000000000000000000000001",
		},
		{"float_to_numeric", fld(bigquery.NumericFieldType), 1e21, "NUMERIC", "1000000000000000000000"},
		{"date", fld(bigquery.DateFieldType), at, "DATE", "2024-01-02"},
		{"time_of_day", fld(bigquery.TimeFieldType), at, "TIME", "03:04:05.678901"},
		{"time_text", fld(bigquery.TimeFieldType), "03:04:05.678901234", "TIME", "03:04:05.678901"},
		{"time_bytes", fld(bigquery.TimeFieldType), []byte("03:04:05.678901234"), "TIME", "03:04:05.678901"},
		{"time_text_short", fld(bigquery.TimeFieldType), "03:04:05.5", "TIME", "03:04:05.5"},
		{"datetime", fld(bigquery.DateTimeFieldType), at, "DATETIME", "2024-01-02 01:04:05.678901"},
		{"timestamp", fld(bigquery.TimestampFieldType), at, "TIMESTAMP", "2024-01-02 01:04:05.678901+00:00"},
		{"time_to_string", fld(bigquery.StringFieldType), at, "STRING", "2024-01-02T03:04:05.678901234+02:00"},
		{"string_to_bytes", fld(bigquery.BytesFieldType), "a", "BYTES", "YQ=="},
		{"bytes_to_string", fld(bigquery.StringFieldType), []byte("a"), "STRING", "a"},
		{"json", fld(bigquery.JSONFieldType), `{"a": 1}`, "JSON", `{"a": 1}`},
		{"json_bytes", fld(bigquery.JSONFieldType), []byte(`{"a": 1}`), "JSON", `{"a": 1}`},
		{"geography", fld(bigquery.GeographyFieldType), "POINT(1 2)", "GEOGRAPHY", "POINT(1 2)"},

		// NULL has the column's type.
		{"null_int64", fld(bigquery.IntegerFieldType), nil, "INT64", nil},
		{"null_float64", fld(bigquery.FloatFieldType), nil, "FLOAT64", nil},
		{"null_bool", fld(bigquery.BooleanFieldType), nil, "BOOL", nil},
		{"null_numeric", sized(fld(bigquery.NumericFieldType), 0, 5, 2), nil, "NUMERIC", nil},
		{"null_bignumeric", fld(bigquery.BigNumericFieldType), nil, "BIGNUMERIC", nil},
		{"null_string_col", sized(fld(bigquery.StringFieldType), 10, 0, 0), nil, "STRING", nil},
		{"null_bytes", fld(bigquery.BytesFieldType), nil, "BYTES", nil},
		{"null_date", fld(bigquery.DateFieldType), nil, "DATE", nil},
		{"null_time", fld(bigquery.TimeFieldType), nil, "TIME", nil},
		{"null_datetime", fld(bigquery.DateTimeFieldType), nil, "DATETIME", nil},
		{"null_timestamp", fld(bigquery.TimestampFieldType), nil, "TIMESTAMP", nil},
		{"null_json", fld(bigquery.JSONFieldType), nil, "JSON", nil},
		{"null_interval", fld(bigquery.IntervalFieldType), nil, "INTERVAL", nil},
		{"null_geography", fld(bigquery.GeographyFieldType), nil, "GEOGRAPHY", nil},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := paramFor(tc.f, tc.v)
			require.NoError(t, err)
			gotType, got := sentParam(t, p)
			require.Equal(t, tc.wantType, gotType)
			require.Equal(t, tc.want, got)

			if tc.f == nil {
				// The conn does the same for a plain arg.
				gotType, got = sentParam(t, tc.v)
				require.Equal(t, tc.wantType, gotType)
				require.Equal(t, tc.want, got)
			}
		})
	}
}

func TestParamFor_Error(t *testing.T) {
	testCases := []struct {
		name string
		f    *bigquery.FieldSchema
		v    any
	}{
		{"unsupported_go_type", nil, struct{ A int }{1}},
		{"uint64_overflow", nil, uint64(math.MaxUint64)},
		{"infinite_decimal", nil, big.NewRat(1, 3)},
		{"array", arr(bigquery.IntegerFieldType), "[1]"},
		{"struct", structXY(), nil},
		{"range", rangeOf(bigquery.DateFieldType), "[2024-01-01, UNBOUNDED)"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := paramFor(tc.f, tc.v)
			require.Error(t, err)
		})
	}
}

func TestParam_Named(t *testing.T) {
	f := newFakeBQ(t)
	f.handle(routeQuery, func(*fakeReq) fakeResp {
		return queryResult("job1", schemaOf(col("a", "INTEGER")), "", rawRowOf("1"))
	})
	db, _ := openFake(t, f, testConfig())
	var got int64
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT @x", sql.Named("x", 1)).Scan(&got))

	var body bq.QueryRequest
	require.NoError(t, json.Unmarshal(f.requests(routeQuery)[0].Body, &body))
	require.Len(t, body.QueryParameters, 1)
	require.Equal(t, "x", body.QueryParameters[0].Name)
}
