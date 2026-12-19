package cli

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestReadOnlyFileURI verifies the "file:" URI that opens a document source's
// ingest cache read-only. The Windows drive path is the regression case:
// without a leading slash, SQLite reads "C:" as the URI authority and fails
// with "invalid uri authority: C:". Paths go through filepath.FromSlash, so on
// Windows they have backslashes, as the real cache path does.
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
			name: "windows_unc",
			path: "//server/share/sq/ingest.db",
			want: "file:////server/share/sq/ingest.db?mode=ro",
		},
		{
			name: "special_chars",
			path: "/tmp/home#1%2F/ingest.db",
			want: "file:///tmp/home%231%252F/ingest.db?mode=ro",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, readOnlyFileURI(filepath.FromSlash(tc.path)))
		})
	}
}

// TestSplitSQLStatements verifies that splitSQLStatements splits only at
// semicolons outside string literals, quoted identifiers and comments.
func TestSplitSQLStatements(t *testing.T) {
	testCases := []struct {
		in   string
		want []string
	}{
		{in: "", want: nil},
		{in: "SELECT 1", want: []string{"SELECT 1"}},
		{in: "SELECT 1;", want: []string{"SELECT 1"}},
		{in: "SELECT 1; DELETE FROM t", want: []string{"SELECT 1", "DELETE FROM t"}},
		{in: "SELECT 'a;b'", want: []string{"SELECT 'a;b'"}},
		{in: `SELECT "a;b"`, want: []string{`SELECT "a;b"`}},
		{in: "SELECT `a;b`", want: []string{"SELECT `a;b`"}},
		{in: "SELECT [a;b]", want: []string{"SELECT [a;b]"}},
		{in: "SELECT 'it''s;'", want: []string{"SELECT 'it''s;'"}},
		{in: "SELECT 1 -- a;b", want: []string{"SELECT 1 -- a;b"}},
		{in: "SELECT 1 /* a;b */", want: []string{"SELECT 1 /* a;b */"}},
		{in: "-- only a comment;", want: nil},
		{in: "SELECT $$a;b$$", want: []string{"SELECT $$a;b$$"}},
		{in: "SELECT $tag$a;$$;b$tag$", want: []string{"SELECT $tag$a;$$;b$tag$"}},
		{in: "SELECT $$a;b$$; DELETE FROM t", want: []string{"SELECT $$a;b$$", "DELETE FROM t"}},
		{in: "SELECT $1; DELETE FROM t", want: []string{"SELECT $1", "DELETE FROM t"}},
		{in: "SELECT $1a$; DELETE FROM t", want: []string{"SELECT $1a$", "DELETE FROM t"}},
		{in: "SELECT $$a;b", want: []string{"SELECT $$a;b"}},
		{in: "SELECT $é$a;b$é$", want: []string{"SELECT $é$a;b$é$"}},
		{in: "SELECT 1 AS a$tag$; SELECT 2", want: []string{"SELECT 1 AS a$tag$", "SELECT 2"}},
		{
			in:   "SELECT 1 AS a$tag$, 'x$tag$;y'; SELECT 2",
			want: []string{"SELECT 1 AS a$tag$, 'x$tag$;y'", "SELECT 2"},
		},
		{in: "SELECT 1 AS a$$b; SELECT 2", want: []string{"SELECT 1 AS a$$b", "SELECT 2"}},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			require.Equal(t, tc.want, splitSQLStatements(tc.in))
		})
	}
}
