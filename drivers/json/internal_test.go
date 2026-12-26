package json

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh/sakila"
)

// export for testing.
var (
	IngestJSON      = ingestJSON
	IngestJSONA     = ingestJSONA
	IngestJSONL     = ingestJSONL
	ColumnOrderFlat = columnOrderFlat
	NewIngestJob    = newIngestJob
	ExecInsertJSONA = execInsertJSONA
)

// IngestJob is exported for testing.
type IngestJob = ingestJob

// newIngestJob is a constructor for the unexported ingestJob type.
// If sampleSize <= 0, a default value is used.
func newIngestJob(fromSrc *source.Source, newRdrFn files.NewReaderFunc, destGrip driver.Grip, sampleSize int,
	flatten bool,
) *ingestJob {
	if sampleSize <= 0 {
		sampleSize = driver.OptIngestSampleSize.Get(fromSrc.Options)
	}

	return &ingestJob{
		fromSrc:    fromSrc,
		newRdrFn:   newRdrFn,
		destGrip:   destGrip,
		sampleSize: sampleSize,
		flatten:    flatten,
		stmtCache:  map[string]map[string]*driver.StmtExecer{},
	}
}

func TestDetectColKindsJSONA(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		tbl       string
		wantKinds []kind.Kind
	}{
		{tbl: sakila.TblActor, wantKinds: sakila.TblActorColKinds()},
		{tbl: sakila.TblFilmActor, wantKinds: sakila.TblFilmActorColKinds()},
		{tbl: sakila.TblPayment, wantKinds: sakila.TblPaymentColKinds()},
	}

	for _, tc := range testCases {
		t.Run(tc.tbl, func(t *testing.T) {
			t.Parallel()

			f, err := os.Open(fmt.Sprintf("testdata/%s.jsona", tc.tbl))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, f.Close()) })

			kinds, _, _, err := detectColKindsJSONA(context.Background(), f, 1000, kind.DecimalRange{})
			require.NoError(t, err)
			require.Equal(t, tc.wantKinds, kinds)
		})
	}
}

// ScanObjectsInArray is a convenience function
// for objectsInArrayScanner.
func ScanObjectsInArray(log *slog.Logger, r io.Reader) (objs []map[string]any, chunks [][]byte, err error) {
	sc := newObjectInArrayScanner(log, r)

	for {
		var obj map[string]any
		var chunk []byte

		obj, chunk, err = sc.next()
		if err != nil {
			return nil, nil, err
		}

		if obj == nil {
			// No more objects to be scanned
			break
		}

		objs = append(objs, obj)
		chunks = append(chunks, chunk)
	}

	return objs, chunks, nil
}

func TestCannotBeJSON(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		in   io.Reader
		want bool
	}{
		{in: strings.NewReader(""), want: true},
		{in: strings.NewReader("{"), want: true},
		{in: strings.NewReader("{}"), want: false},
		{in: strings.NewReader(`{"key": "value"}`), want: false},
		{in: strings.NewReader(`abcd`), want: true},
	}

	for i, tc := range testCases {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()

			got := cannotBeJSON(tc.in)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestMaybeFloatToInt(t *testing.T) {
	t.Parallel()

	// The largest and smallest float64 values strictly inside the int64
	// range. Adjacent float64 values are 1024 apart at this magnitude.
	const (
		maxBelow = 1<<63 - 1024
		minAbove = -(1 << 63) + 1024
	)

	testCases := []struct {
		name string
		in   any
		want any
	}{
		{name: "nil", in: nil, want: nil},
		{name: "string", in: "1", want: "1"},
		{name: "bool", in: true, want: true},
		{name: "int64", in: int64(7), want: int64(7)},
		{name: "zero", in: 0.0, want: int64(0)},
		{name: "neg_zero", in: math.Copysign(0, -1), want: int64(0)},
		{name: "one", in: 1.0, want: int64(1)},
		{name: "neg_one", in: -1.0, want: int64(-1)},
		{name: "fraction", in: 1.5, want: 1.5},
		{name: "neg_fraction", in: -1.5, want: -1.5},
		{name: "smallest_nonzero", in: math.SmallestNonzeroFloat64, want: math.SmallestNonzeroFloat64},
		{name: "2^53", in: float64(1 << 53), want: int64(1 << 53)},
		{name: "max_below_2^63", in: math.Nextafter(1<<63, 0), want: int64(maxBelow)},
		{name: "min_above_-2^63", in: math.Nextafter(-(1 << 63), 0), want: int64(minAbove)},
		{name: "2^63", in: float64(1 << 63), want: float64(1 << 63)},
		{name: "-2^63", in: float64(-(1 << 63)), want: float64(-(1 << 63))},
		{name: "1e19", in: 1e19, want: 1e19},
		{name: "neg_1e19", in: -1e19, want: -1e19},
		{name: "max_float64", in: math.MaxFloat64, want: math.MaxFloat64},
		{name: "neg_max_float64", in: -math.MaxFloat64, want: -math.MaxFloat64},
		{name: "pos_inf", in: math.Inf(1), want: math.Inf(1)},
		{name: "neg_inf", in: math.Inf(-1), want: math.Inf(-1)},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, maybeFloatToInt(tc.in))
		})
	}

	t.Run("nan", func(t *testing.T) {
		t.Parallel()
		got, ok := maybeFloatToInt(math.NaN()).(float64)
		require.True(t, ok)
		require.True(t, math.IsNaN(got))
	})
}

// TestProcessor_LeadingEmpties verifies that objects with no fields to store,
// before the first that has one, are counted and not held in memory. After
// that, an empty object is held, to keep its place among the others.
func TestProcessor_LeadingEmpties(t *testing.T) {
	proc := newProcessor(true, kind.DecimalRange{})
	process := func(chunk string) {
		obj, err := decodeJSONLLine([]byte(chunk))
		require.NoError(t, err)
		_, err = proc.processObject(obj, []byte(chunk))
		require.NoError(t, err)
	}

	for range 10 {
		process(`{}`)
		process(`{"n": {}}`)
	}
	require.Equal(t, 20, proc.leadingEmpties)
	require.Empty(t, proc.unwrittenObjVals)

	process(`{"a": 1}`)
	process(`{}`)
	require.Equal(t, 20, proc.leadingEmpties)
	require.Len(t, proc.unwrittenObjVals, 2)
}

// TestObjectsInArrayScanner_LastObject verifies that the scanner checks what
// follows the array before it returns the last object, because type detection
// can stop there.
func TestObjectsInArrayScanner_LastObject(t *testing.T) {
	for _, input := range []string{`[{"a":1}]x`, `[{"a":1}] [{"a":2}]`} {
		sc := newObjectInArrayScanner(slog.New(slog.DiscardHandler), strings.NewReader(input))
		obj, _, err := sc.next()
		require.Error(t, err, input)
		require.Nil(t, obj, input)
	}
}
