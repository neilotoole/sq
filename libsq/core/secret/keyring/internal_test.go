package keyring

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
)

func Test_exists(t *testing.T) {
	errBackend := errors.New("backend unavailable")

	testCases := []struct {
		name       string
		listed     []string
		listErr    error
		resolveErr error
		want       bool
		wantErr    error

		// wantResolve is true if the entry should be read.
		wantResolve bool
	}{
		{name: "listed", listed: []string{"a"}, want: true},
		{name: "not_listed_but_resolves", listed: []string{"b"}, want: true, wantResolve: true},
		{name: "list_fails_but_resolves", listErr: errBackend, want: true, wantResolve: true},
		{name: "missing", resolveErr: secret.ErrNotFound, wantResolve: true},
		// A backend error must not be reported as a missing entry.
		{name: "backend_error", listErr: errBackend, resolveErr: errBackend, wantErr: errBackend, wantResolve: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var resolved bool
			got, err := exists(t.Context(), "a",
				func(context.Context) ([]string, error) { return tc.listed, tc.listErr },
				func(context.Context, string) (string, error) {
					resolved = true
					return "secret", tc.resolveErr
				},
			)
			require.ErrorIs(t, err, tc.wantErr)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.wantResolve, resolved)
		})
	}
}
