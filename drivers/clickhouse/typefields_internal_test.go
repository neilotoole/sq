package clickhouse

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlz"
)

func TestClickHouseTypeFields(t *testing.T) {
	const tuple = "Tuple(`a,(b)` Array(Nullable(Decimal(9, 0))), \"d)\" Enum8('don\\'t,)' = 1))"
	const typedJSON = "JSON(max_dynamic_paths=17, `path,with)paren` Tuple(UInt8, String), SKIP skip_me)"
	tests := []struct {
		native   string
		base     string
		params   *sqlz.TypeParams
		nullable bool
	}{
		{"UInt64", "UInt64", nil, false},
		{"DateTime", "DateTime", nil, false},
		{"DateTime('America/Denver')", "DateTime", &sqlz.TypeParams{TimeZone: sqlz.TimeZone{Name: "America/Denver"}}, false},
		{
			"DateTime64(0, 'UTC')", "DateTime64",
			&sqlz.TypeParams{DatetimePrecision: new(int64(0)), TimeZone: sqlz.TimeZone{Name: "UTC"}}, false,
		},
		{"Nullable(DateTime('UTC'))", "DateTime", &sqlz.TypeParams{TimeZone: sqlz.TimeZone{Name: "UTC"}}, true},
		{"Array(DateTime('UTC'))", "Array(DateTime('UTC'))", nil, false},
		{"Time64(0)", "Time64", &sqlz.TypeParams{DatetimePrecision: new(int64(0))}, false},
		{"Nullable(Decimal(9, 0))", "Decimal", &sqlz.TypeParams{Precision: new(int64(9)), Scale: new(int64(0))}, true},
		{
			native:   "LowCardinality(Nullable(FixedString(5)))",
			base:     "FixedString",
			params:   &sqlz.TypeParams{Length: new(int64(5)), LowCardinality: true},
			nullable: true,
		},
		{"Array(LowCardinality(Nullable(String)))", "Array(LowCardinality(Nullable(String)))", nil, false},
		{tuple, tuple, nil, false},
		{"JSON", "JSON", nil, false},
		{"JSON(x UInt8)", "JSON(x UInt8)", nil, false},
		{"JSON(x String)", "JSON(x String)", nil, false},
		{typedJSON, typedJSON, nil, false},
		{"JSON(max_dynamic_paths=17, max_dynamic_types=8, SKIP REGEXP 'x,y')", "JSON", nil, false},
		{"Dynamic(max_types=8)", "Dynamic", nil, false},
		{"LowCardinality(Enum8('don''t,)' = 1))", "Enum8", &sqlz.TypeParams{LowCardinality: true}, false},
		{"Nullable(Enum16('a,(b)' = 1, 'don\\'t' = 2))", "Enum16", nil, true},
		{"AggregateFunction(quantile(0.99), UInt64)", "AggregateFunction", nil, false},
		{"Nullable(FixedString(5)", "Nullable(FixedString(5)", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.native, func(t *testing.T) {
			got := parseClickHouseType(tt.native)
			require.Equal(t, tt.base, got.baseType())
			require.Equal(t, tt.params, got.typeParams())
			require.Equal(t, tt.nullable, got.nullable)
		})
	}
}
