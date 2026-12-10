package diff

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

func TestDataConcurrency(t *testing.T) {
	newSrc := func(handle string, maxOpen int) *source.Source {
		src := &source.Source{Handle: handle}
		if maxOpen >= 0 {
			src.Options = options.Options{driver.OptConnMaxOpen.Key(): maxOpen}
		}
		return src
	}

	testCases := []struct {
		name        string
		max1, max2  int // conn.max-open of each source; -1 is unset.
		sameSrc     bool
		concurrency int
		want        int
		wantErr     bool
	}{
		{name: "no_limits", max1: -1, max2: -1, concurrency: 16, want: 16},
		{name: "no_limits_unbounded", max1: -1, max2: -1, concurrency: -1, want: -1},
		{name: "zero_is_no_limit", max1: 0, max2: 0, concurrency: 16, want: 16},
		{name: "left_limit", max1: 4, max2: -1, concurrency: 16, want: 4},
		{name: "right_limit", max1: -1, max2: 4, concurrency: 16, want: 4},
		{name: "lower_limit", max1: 3, max2: 5, concurrency: 16, want: 3},
		{name: "limit_above_concurrency", max1: 20, max2: 20, concurrency: 16, want: 16},
		{name: "limit_unbounded", max1: 1, max2: 1, concurrency: -1, want: 1},
		{name: "limit_sequential", max1: 1, max2: 1, concurrency: 0, want: 0},
		{name: "same_source", max1: 6, sameSrc: true, concurrency: 16, want: 3},
		{name: "same_source_odd", max1: 3, sameSrc: true, concurrency: 16, want: 1},
		{name: "same_source_no_limit", max1: -1, sameSrc: true, concurrency: 16, want: 16},
		{name: "same_source_max_open_1", max1: 1, sameSrc: true, concurrency: 16, wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			src1 := newSrc("@a", tc.max1)
			src2 := src1
			if !tc.sameSrc {
				src2 = newSrc("@b", tc.max2)
			}

			got, err := dataConcurrency(tc.concurrency, src1, src2)
			if tc.wantErr {
				require.ErrorContains(t, err, "needs two connections")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
