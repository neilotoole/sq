package diff

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestDataConcurrency(t *testing.T) {
	// unset leaves a source's conn.max-open unset.
	const unset = math.MinInt

	newSrc := func(handle string, typ drivertype.Type, maxOpen int) *source.Source {
		src := &source.Source{Handle: handle, Type: typ}
		if maxOpen != unset {
			src.Options = options.Options{driver.OptConnMaxOpen.Key(): maxOpen}
		}
		return src
	}
	isSQL := func(src *source.Source) bool { return src.Type == drivertype.SQLite }

	testCases := []struct {
		name       string
		max1, max2 int // conn.max-open of each source.
		sameSrc    bool
		// doc makes the sources document sources, whose conn.max-open
		// doesn't limit the pool that their queries use.
		doc         bool
		concurrency int
		want        int
		wantErr     bool
	}{
		{name: "no_limits", max1: unset, max2: unset, concurrency: 16, want: 16},
		{name: "no_limits_unbounded", max1: unset, max2: unset, concurrency: -1, want: -1},
		{name: "zero_is_no_limit", max1: 0, max2: 0, concurrency: 16, want: 16},
		{name: "negative_is_no_limit", max1: -1, max2: 4, concurrency: 16, want: 16},
		{name: "left_limit", max1: 4, max2: unset, concurrency: 16, want: 16},
		{name: "right_limit", max1: unset, max2: 4, concurrency: 16, want: 16},
		{name: "lower_limit", max1: 3, max2: 5, concurrency: 16, want: 3},
		{name: "limit_above_concurrency", max1: 20, max2: 20, concurrency: 16, want: 16},
		{name: "limit_unbounded", max1: 1, max2: 1, concurrency: -1, want: 1},
		{name: "limit_sequential", max1: 1, max2: 1, concurrency: 0, want: 0},
		{name: "same_source", max1: 6, sameSrc: true, concurrency: 16, want: 3},
		{name: "same_source_odd", max1: 3, sameSrc: true, concurrency: 16, want: 1},
		{name: "same_source_no_limit", max1: unset, sameSrc: true, concurrency: 16, want: 16},
		{name: "same_source_max_open_1", max1: 1, sameSrc: true, concurrency: 16, wantErr: true},
		{name: "doc_limit", max1: 1, max2: 1, doc: true, concurrency: 16, want: 16},
		{name: "doc_same_source_max_open_1", max1: 1, sameSrc: true, doc: true, concurrency: 16, want: 16},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			typ := drivertype.SQLite
			if tc.doc {
				typ = drivertype.CSV
			}
			src1 := newSrc("@a", typ, tc.max1)
			src2 := src1
			if !tc.sameSrc {
				src2 = newSrc("@b", typ, tc.max2)
			}

			got, err := dataConcurrency(tc.concurrency, isSQL, src1, src2)
			if tc.wantErr {
				require.ErrorContains(t, err, "needs two connections")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
