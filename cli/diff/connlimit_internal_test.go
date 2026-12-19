package diff

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDataConcurrency(t *testing.T) {
	testCases := []struct {
		name             string
		max1, max2       int
		concurrency      int
		want             int
		remote1, remote2 bool
		shared, wantErr  bool
	}{
		{name: "no_limits", concurrency: 16, want: 16},
		{name: "no_limits_unbounded", concurrency: -1, want: -1},
		{name: "left_limit", max1: 4, concurrency: 16, want: 16},
		{name: "right_limit", max2: 4, concurrency: 16, want: 16},
		{name: "possible_remote_left_limit", remote1: true, max2: 4, concurrency: 16, want: 4},
		{name: "possible_remote_right_limit", max1: 4, remote2: true, concurrency: 16, want: 4},
		{name: "no_known_remote_limits", remote1: true, remote2: true, concurrency: 16, want: 16},
		{name: "lower_limit", max1: 3, max2: 5, concurrency: 16, want: 3},
		{name: "limit_above_concurrency", max1: 20, max2: 20, concurrency: 16, want: 16},
		{name: "limit_unbounded", max1: 1, max2: 1, concurrency: -1, want: 1},
		{name: "limit_sequential", max1: 1, max2: 1, concurrency: 0, want: 0},
		{name: "shared_pool", max1: 6, shared: true, concurrency: 16, want: 3},
		{name: "shared_pool_odd", max1: 3, shared: true, concurrency: 16, want: 1},
		{name: "shared_pool_no_limit", shared: true, concurrency: 16, want: 16},
		{name: "shared_pool_max_open_1", max1: 1, shared: true, concurrency: 16, wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			left := poolLimit{maxOpen: tc.max1, embedded: !tc.remote1}
			right := poolLimit{maxOpen: tc.max2, embedded: !tc.remote2}
			got, err := dataConcurrency(tc.concurrency, "@a", tc.shared, left, right)
			if tc.wantErr {
				require.ErrorContains(t, err, "needs two connections")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
