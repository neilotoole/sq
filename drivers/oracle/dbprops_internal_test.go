package oracle

import (
	"context"
	"database/sql"
	"strconv"
	"testing"

	goora "github.com/sijms/go-ora/v2/network"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

func TestDBPropertiesFallback(t *testing.T) {
	for _, code := range []int{942, 1031, 904, 0} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			sentinel := errz.New("fallback failed")
			fallbackCalls := 0
			got, err := dbPropertiesWith(t.Context(), nil,
				func(context.Context, sqlz.DB) (map[string]any, error) {
					if code == 0 {
						return map[string]any{"name": "value"}, nil
					}
					return nil, errw(goora.NewOracleError(code))
				},
				func(context.Context, sqlz.DB) (map[string]any, error) {
					fallbackCalls++
					if code == 1031 {
						return nil, sentinel
					}
					return map[string]any{"db_name": "test"}, nil
				})
			switch code {
			case 942:
				require.NoError(t, err)
				require.Equal(t, map[string]any{"db_name": "test"}, got)
				require.Equal(t, 1, fallbackCalls)
			case 1031:
				require.ErrorIs(t, err, sentinel)
				require.Equal(t, 1, fallbackCalls)
			case 904:
				require.True(t, hasErrCode(err, code))
				require.Zero(t, fallbackCalls)
			default:
				require.NoError(t, err)
				require.Equal(t, map[string]any{"name": "value"}, got)
				require.Zero(t, fallbackCalls)
			}
		})
	}
}

func TestConvertParam(t *testing.T) {
	for _, tc := range []struct {
		typ   int64
		value string
		want  any
	}{
		{1, "TRUE", true},
		{1, "FALSE", false},
		{1, "MAYBE", "MAYBE"},
		{2, "AMERICAN", "AMERICAN"},
		{3, "300", int64(300)},
		{6, "4889294236", int64(4889294236)},
	} {
		t.Run(tc.value, func(t *testing.T) {
			require.Equal(t, tc.want, convertParam(tc.typ, sql.NullString{String: tc.value, Valid: true}))
		})
	}
	require.Nil(t, convertParam(3, sql.NullString{}))
}
