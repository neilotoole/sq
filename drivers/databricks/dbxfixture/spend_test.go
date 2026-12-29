package dbxfixture

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMonthSpend(t *testing.T) {
	testCases := []struct {
		name    string
		state   string
		rows    [][]*string
		want    float64
		wantErr string
	}{
		{name: "spend", state: stateSucceeded, rows: [][]*string{{strp("160.648027"), strp("0")}}, want: 160.648027},
		{name: "none", state: stateSucceeded, rows: [][]*string{{strp("0.0"), strp("0")}}, want: 0},
		{name: "exponent", state: stateSucceeded, rows: [][]*string{{strp("1.5E-5"), strp("0")}}, want: 0.000015},
		{
			name: "unpriced", state: stateSucceeded,
			rows: [][]*string{{strp("1.0"), strp("3")}}, wantErr: "3 usage records have no price",
		},
		{name: "no_rows", state: stateSucceeded, wantErr: "unexpected result shape"},
		{name: "null", state: stateSucceeded, rows: [][]*string{{nil, strp("0")}}, wantErr: "unexpected result shape"},
		{name: "not_a_number", state: stateSucceeded, rows: [][]*string{{strp("x"), strp("0")}}, wantErr: "parse amount"},
		{name: "query_failed", state: stateFailed, wantErr: "query month spend"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeAPI{onSubmit: func(w http.ResponseWriter, _ *http.Request, stmt string) {
				if stmt != spendQuery {
					http.Error(w, "unexpected statement", http.StatusTeapot)
					return
				}
				writeJSON(w, http.StatusOK, stmtJSON("s1", tc.state, tc.rows))
			}}
			got, err := newTestFixture(t, newTestClient(t, api)).MonthSpend(context.Background())
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.InDelta(t, tc.want, got, 1e-9)
		})
	}
}
