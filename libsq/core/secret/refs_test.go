package secret_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
)

func TestExtractRefs(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []secret.Ref
	}{
		{
			name: "single keyring ref",
			in:   "postgres://alice:${keyring:my_db_pw}@db/sakila",
			want: []secret.Ref{{Scheme: "keyring", Path: "my_db_pw"}},
		},
		{
			name: "multiple refs across schemes",
			in:   "a ${keyring:x} and ${vault:y} and ${keyring:z}",
			want: []secret.Ref{
				{Scheme: "keyring", Path: "x"},
				{Scheme: "vault", Path: "y"},
				{Scheme: "keyring", Path: "z"},
			},
		},
		{
			name: "no placeholders",
			in:   "no placeholders here",
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := secret.ExtractRefs(tc.in)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestExtractRefs_Malformed(t *testing.T) {
	_, err := secret.ExtractRefs("${malformed")
	require.Error(t, err)
}

func TestReplaceRefs(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{in: "no refs", want: "no refs"},
		{in: "a${env:X}b${keyring:y}c", want: "a<0:env:X>b<1:keyring:y>c"},
		// A $$-escaped copy that textually matches a later reference is
		// literal text and is copied unchanged.
		{in: "$${env:X}/${env:X}", want: "$${env:X}/<0:env:X>"},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, err := secret.ReplaceRefs(tc.in, func(i int, ref secret.Ref) string {
				return fmt.Sprintf("<%d:%s:%s>", i, ref.Scheme, ref.Path)
			})
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}

	_, err := secret.ReplaceRefs("${malformed", func(int, secret.Ref) string { return "" })
	require.Error(t, err)
}

func TestRefSpans(t *testing.T) {
	tests := []struct {
		in   string
		want [][2]int
	}{
		{in: "no refs", want: nil},
		{in: "a${env:X}b${keyring:y}c", want: [][2]int{{1, 9}, {10, 22}}},
		// A $$-escaped copy of a reference is literal text.
		{in: "$${env:X}/${env:X}", want: [][2]int{{10, 18}}},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, err := secret.RefSpans(tc.in)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			refs, err := secret.ExtractRefs(tc.in)
			require.NoError(t, err)
			require.Len(t, got, len(refs))
			for i, span := range got {
				require.Equal(t, "${"+refs[i].Scheme+":"+refs[i].Path+"}", tc.in[span[0]:span[1]])
			}
		})
	}

	_, err := secret.RefSpans("${malformed")
	require.Error(t, err)
}
