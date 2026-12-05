package csv

import (
	"bytes"
	"encoding/csv"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func Test_detectHeaderRow(t *testing.T) {
	testCases := []struct {
		fp    string
		comma rune // zero value uses comma
		want  bool
	}{
		{fp: "testdata/sakila-csv/actor.csv", want: true},
		{fp: "testdata/sakila-csv-noheader/actor.csv", want: false},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.fp), func(t *testing.T) {
			recs := readAllRecs(t, tc.comma, tc.fp)

			gotHasHeader, err := detectHeaderRow(recs)
			require.NoError(t, err)
			require.Equal(t, tc.want, gotHasHeader)
		})
	}
}

// Test_detectHeaderRow_UUID verifies that a UUID column doesn't make a
// headerless file look like it has a header. Header detection counts
// kind.UUID as kind.Text, as it did before kind.UUID existed, so a first
// row holding a UUID (or a blank) where later rows hold free text (or UUIDs)
// isn't taken for a header.
func Test_detectHeaderRow_UUID(t *testing.T) {
	const (
		u1 = "F47AC10B-58CC-4372-A567-0E02B2C3D479"
		u2 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	)

	testCases := []struct {
		name string
		recs [][]string
		want bool
	}{
		{
			name: "uuid_then_freeform",
			recs: [][]string{{u1, "Alice"}, {"freeform", "Bob"}},
			want: false,
		},
		{
			name: "blank_then_uuids",
			recs: [][]string{{"", "Alice"}, {u1, "Bob"}, {u2, "Carol"}},
			want: false,
		},
		{
			name: "all_uuids",
			recs: [][]string{{u1, "Alice"}, {u2, "Bob"}},
			want: false,
		},
		{
			// An int column still drives detection of a real header row.
			name: "header_with_int_col",
			recs: [][]string{{"id", "name", "age"}, {u1, "Alice", "30"}, {u2, "Bob", "40"}},
			want: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotHasHeader, err := detectHeaderRow(tc.recs)
			require.NoError(t, err)
			require.Equal(t, tc.want, gotHasHeader)
		})
	}
}

func readAllRecs(t *testing.T, comma rune, fp string) [][]string {
	t.Helper()
	b, err := os.ReadFile(fp)
	require.NoError(t, err)

	cr := csv.NewReader(&crFilterReader{r: bytes.NewReader(b)})
	if comma != rune(0) {
		cr.Comma = comma
	}

	recs, err := cr.ReadAll()
	require.NoError(t, err)
	return recs
}
