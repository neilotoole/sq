package record_test

import (
	"math"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/testh/tu"
)

func TestEqual(t *testing.T) {
	mar1UTC, _ := timez.ParseDateUTC("2023-03-01")
	mar31UTC, _ := timez.ParseDateUTC("2023-03-31")

	stdRec1 := record.Record{
		nil,
		int64(1),
		1.1,
		false,
		"a",
		[]byte("a"),
		mar1UTC,
		decimal.New(7777, -2),
	}

	stdRec2 := record.Record{
		nil,
		int64(2),
		2.2,
		true,
		"b",
		[]byte("b"),
		mar31UTC,
		decimal.New(8888, -2),
	}

	testCases := []struct {
		a    record.Record
		b    record.Record
		want bool
	}{
		{nil, nil, true},
		{stdRec1, nil, false},
		{stdRec1, record.Record{}, false},
		{stdRec1[0:3], stdRec1[0:3], true},
		{stdRec1[0:3], stdRec1[0:4], false},
		{stdRec1, stdRec1, true},
		{stdRec1, stdRec2, false},
		// A matching time or decimal field must not end the comparison: a
		// later field that differs makes the records unequal. See #1775.
		{record.Record{mar1UTC, "a"}, record.Record{mar1UTC, "b"}, false},
		{record.Record{decimal.New(15, -1), "a"}, record.Record{decimal.New(15, -1), "b"}, false},
		{record.Record{mar1UTC, decimal.New(15, -1), int64(1)}, record.Record{mar1UTC, decimal.New(15, -1), int64(2)}, false},
		{record.Record{mar1UTC, decimal.New(15, -1), int64(1)}, record.Record{mar1UTC, decimal.New(15, -1), int64(1)}, true},
		// Records that differ only in a time or decimal field are unequal.
		{record.Record{mar1UTC, "a"}, record.Record{mar31UTC, "a"}, false},
		{record.Record{decimal.New(15, -1), "a"}, record.Record{decimal.New(16, -1), "a"}, false},
		// Two NaN values are equal, so identical rows that hold NaN aren't
		// reported as changed by sq diff. NaN is not equal to a number.
		{record.Record{math.NaN()}, record.Record{math.NaN()}, true},
		{record.Record{mar1UTC, math.NaN(), "a"}, record.Record{mar1UTC, math.NaN(), "a"}, true},
		{record.Record{math.NaN(), "a"}, record.Record{math.NaN(), "b"}, false},
		{record.Record{math.NaN()}, record.Record{1.1}, false},
		{record.Record{1.1}, record.Record{math.NaN()}, false},
		{record.Record{math.Inf(1)}, record.Record{math.Inf(1)}, true},
		// There is no type coercion: a float64 never equals an int64. And -0
		// equals 0, as with the == operator.
		{record.Record{float64(1)}, record.Record{int64(1)}, false},
		{record.Record{int64(1)}, record.Record{float64(1)}, false},
		{record.Record{math.Copysign(0, -1)}, record.Record{0.0}, true},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.a, tc.b), func(t *testing.T) {
			_, err := record.Valid(tc.a)
			require.NoError(t, err)
			_, err = record.Valid(tc.b)
			require.NoError(t, err)

			got := record.Equal(tc.a, tc.b)
			require.Equal(t, tc.want, got)
		})
	}
}
