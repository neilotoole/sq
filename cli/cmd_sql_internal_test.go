package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestReadOnlyFileURI verifies the "file:" URI that opens a document source's
// ingest cache read-only. The Windows drive path is the regression case:
// without a leading slash, SQLite reads "C:" as the URI authority and fails
// with "invalid uri authority: C:".
func TestReadOnlyFileURI(t *testing.T) {
	testCases := []struct {
		name string
		path string
		want string
	}{
		{
			name: "unix",
			path: "/home/sq/.cache/sq/ingest.db",
			want: "file:///home/sq/.cache/sq/ingest.db?mode=ro",
		},
		{
			name: "windows_drive",
			path: "C:/Users/sq/AppData/Local/sq/ingest.db",
			want: "file:///C:/Users/sq/AppData/Local/sq/ingest.db?mode=ro",
		},
		{
			name: "special_chars",
			path: "/tmp/home#1%2F/ingest.db",
			want: "file:///tmp/home%231%252F/ingest.db?mode=ro",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, readOnlyFileURI(tc.path))
		})
	}
}
