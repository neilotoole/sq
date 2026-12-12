package databricks_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/libsq/core/kind"
)

func TestKindFromDBTypeName(t *testing.T) {
	testCases := []struct {
		want      kind.Kind
		typeNames []string
	}{
		{kind.Int, []string{"TINYINT", "SMALLINT", "INT", "BIGINT", "BYTE", "SHORT", "LONG", "int"}},
		{kind.Float, []string{"FLOAT", "DOUBLE"}},
		{kind.Decimal, []string{"DECIMAL", "decimal(5,2)"}},
		{kind.Text, []string{
			"STRING", "VARCHAR", "varchar(45)", "CHAR", "char(5)",
			"string collate UTF8_LCASE", "STRING COLLATE UNICODE_CI",
		}},
		{kind.Bool, []string{"BOOLEAN"}},
		{kind.Date, []string{"DATE"}},
		{kind.Time, []string{"TIME", "time(6)"}},
		{kind.Datetime, []string{"TIMESTAMP", "TIMESTAMP_NTZ", "timestamp_ntz"}},
		{kind.Bytes, []string{"BINARY"}},
		{kind.Text, []string{"ARRAY", "array<string>", "MAP", "STRUCT", "VARIANT", "INTERVAL", "VOID"}},
		{kind.Text, []string{"interval day to second", "INTERVAL_DAY_TIME", "INTERVAL_YEAR_MONTH"}},
		{kind.Text, []string{"GEOMETRY", "GEOMETRY(0)", "geography(4326)", "GEOMETRY(ANY)"}},
		{kind.Unknown, []string{"nonsense"}},
	}

	ctx := context.Background()
	for _, tc := range testCases {
		for _, typeName := range tc.typeNames {
			t.Run(typeName, func(t *testing.T) {
				require.Equal(t, tc.want, databricks.KindFromDBTypeName(ctx, "col", typeName))
			})
		}
	}
}

// TestMungeDate checks that a DATE value becomes UTC midnight of its date:
// the UTC date of a UTC-midnight instant, as the driver's Arrow path gives,
// and otherwise the value's own date, as its legacy path gives, including
// where local midnight doesn't exist and Go resolves it forward, as in Cairo.
// Where Go resolves it back, mungeDate can return the day before (see
// mungeDate).
func TestMungeDate(t *testing.T) {
	la, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	require.NoError(t, err)
	cairo, err := time.LoadLocation("Africa/Cairo")
	require.NoError(t, err)

	// 2010-04-30 starts with a DST gap in Cairo: local midnight doesn't
	// exist, and the legacy path gives 01:00.
	require.NotEqual(t, 0, time.Date(2010, 4, 30, 0, 0, 0, 0, cairo).Hour())

	feb15 := time.Date(2006, 2, 15, 0, 0, 0, 0, time.UTC)
	apr30 := time.Date(2010, 4, 30, 0, 0, 0, 0, time.UTC)

	testCases := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		{"utc_midnight", feb15, feb15},
		{"utc_midnight_in_la", feb15.In(la), feb15},
		{"la_midnight", time.Date(2006, 2, 15, 0, 0, 0, 0, la), feb15},
		{"tokyo_midnight", time.Date(2006, 2, 15, 0, 0, 0, 0, tokyo), feb15},
		{"cairo_gap", time.Date(2010, 4, 30, 1, 0, 0, 0, cairo), apr30},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := databricks.MungeDate(tc.in)
			require.Equal(t, time.UTC, got.Location())
			require.True(t, tc.want.Equal(got), "want %s, got %s", tc.want, got)
		})
	}
}
