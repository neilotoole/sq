package record_test

import (
	"math"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/testh/tu"
)

func TestEqual(t *testing.T) {
	mar1UTC, _ := timez.ParseDateUTC("2023-03-01")
	mar31UTC, _ := timez.ParseDateUTC("2023-03-31")

	// noonPlus1 and onePlus2 are the same instant at different UTC offsets.
	// Both zones are unnamed, as when a time with an offset is parsed from
	// text. See #1843.
	noonPlus1 := time.Date(2024, 1, 1, 12, 0, 0, 0, time.FixedZone("", 3600))
	onePlus2 := time.Date(2024, 1, 1, 13, 0, 0, 0, time.FixedZone("", 7200))
	noonPlus1b := time.Date(2024, 1, 1, 12, 0, 0, 0, time.FixedZone("", 3600))
	// Parse in UTC, as sq's SQLite driver does, so that the result doesn't
	// depend on the local time zone: time.Parse uses time.Local for an offset
	// that matches it.
	parsedPlus1, err := time.ParseInLocation(time.RFC3339, "2024-01-01T12:00:00+01:00", time.UTC)
	require.NoError(t, err)
	parsedPlus2, err := time.ParseInLocation(time.RFC3339, "2024-01-01T13:00:00+02:00", time.UTC)
	require.NoError(t, err)
	// namedX1 and namedX2 are the same instant in zones that share a name but
	// not an offset. namedX1b is namedX1 in a separate zone value: Go caches
	// unnamed whole-hour zones, so noonPlus1 and noonPlus1b share a location,
	// but it doesn't cache named zones, so namedX1 and namedX1b don't.
	namedX1 := time.Date(2024, 1, 1, 12, 0, 0, 0, time.FixedZone("X", 3600))
	namedX1b := time.Date(2024, 1, 1, 12, 0, 0, 0, time.FixedZone("X", 3600))
	namedX2 := time.Date(2024, 1, 1, 13, 0, 0, 0, time.FixedZone("X", 7200))
	require.NotSame(t, namedX1.Location(), namedX1b.Location())
	namedEST := time.Date(2024, 1, 1, 7, 0, 0, 0, time.FixedZone("EST", -5*3600))
	unnamedMinus5 := time.Date(2024, 1, 1, 7, 0, 0, 0, time.FixedZone("", -5*3600))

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
		// The same instant at a different UTC offset is a different value: it
		// prints differently. See #1843.
		{record.Record{noonPlus1}, record.Record{onePlus2}, false},
		{record.Record{parsedPlus1}, record.Record{parsedPlus2}, false},
		{record.Record{namedX1}, record.Record{namedX2}, false},
		{record.Record{noonPlus1}, record.Record{noonPlus1b}, true},
		{record.Record{namedX1}, record.Record{namedX1b}, true},
		{record.Record{namedEST}, record.Record{unnamedMinus5}, false},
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
