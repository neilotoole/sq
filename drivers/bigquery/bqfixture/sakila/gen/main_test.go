package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// srcFromTest and outFromTest are defaultSrc and defaultOut, relative to this
// package.
const (
	srcFromTest = "../../../../databricks/dbxfixture/sakila"
	outFromTest = ".."
)

// TestGenerate_Committed verifies that the committed files are what the
// generator writes for Databricks' current files. Row data is compared after
// decompression, because the compressed bytes can change with the Go version.
func TestGenerate_Committed(t *testing.T) {
	files, err := generate(srcFromTest)
	require.NoError(t, err)
	require.Len(t, files, 3+16)

	committed := readFiles(t, outFromTest)
	for name, want := range files {
		var got []byte
		if strings.HasPrefix(name, "data/") {
			name += ".gz"
			got = gunzip(t, committed[name])
		} else {
			// Git can check the file out with CRLF on Windows.
			got = bytes.ReplaceAll(committed[name], []byte("\r\n"), []byte("\n"))
		}
		// Not require.Equal, whose diff of the row data would be huge.
		require.True(t, bytes.Equal(want, got), "%s is out of date", name)
		delete(committed, name)
	}
	require.Empty(t, committed, "files that the generator doesn't write")
}

func TestRun_Deterministic(t *testing.T) {
	tu.SkipShort(t, true) // Slow with the race detector.

	first, second := tu.TempDir(t), tu.TempDir(t)
	require.NoError(t, run(srcFromTest, first))
	require.NoError(t, run(srcFromTest, second))

	want, got := readFiles(t, first), readFiles(t, second)
	require.Len(t, want, 3+16)
	require.Len(t, got, len(want))
	for name := range want {
		require.True(t, bytes.Equal(want[name], got[name]), name)
	}
}

// readFiles returns the content of each file below dir, by its slash-separated
// path, except for Go files.
func readFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) == ".go" {
			return err
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(name)], err = os.ReadFile(path)
		return err
	}))
	return files
}

func TestPortTables(t *testing.T) {
	const src = `-- A comment.
CREATE TABLE t (
  id INT NOT NULL,
  small SMALLINT,
  name VARCHAR(45) NOT NULL,
  code CHAR(20),
  amount DECIMAL(5,2),
  active BOOLEAN,
  picture BINARY,
  tags ARRAY<STRING>,
  at TIMESTAMP_NTZ,
  PRIMARY KEY (id, small)
);
`
	const want = `CREATE TABLE t (
  id INT64 NOT NULL,
  small INT64,
  name STRING(45) NOT NULL,
  code STRING(20),
  amount NUMERIC(5,2),
  active BOOL,
  picture BYTES,
  tags ARRAY<STRING>,
  at DATETIME,
  PRIMARY KEY (id, small) NOT ENFORCED
);
`
	require.Equal(t, want, portTables(src))
}

func TestPortConstraints(t *testing.T) {
	const src = `-- A comment.
ALTER TABLE film ADD CONSTRAINT fk_a
  FOREIGN KEY (a_id) REFERENCES a (id);
ALTER TABLE film ADD CONSTRAINT fk_b
  FOREIGN KEY (b_id) REFERENCES b (id);
ALTER TABLE film ADD CONSTRAINT CHECK_x
  CHECK (x IN ('G', 'PG'));

ALTER TABLE store ADD CONSTRAINT fk_c
  FOREIGN KEY (c_id) REFERENCES c (id);
`
	const want = `ALTER TABLE film
  ADD CONSTRAINT fk_a FOREIGN KEY (a_id) REFERENCES a (id) NOT ENFORCED,
  ADD CONSTRAINT fk_b FOREIGN KEY (b_id) REFERENCES b (id) NOT ENFORCED;

ALTER TABLE store
  ADD CONSTRAINT fk_c FOREIGN KEY (c_id) REFERENCES c (id) NOT ENFORCED;
`
	require.Equal(t, want, portConstraints(src))
}

func TestPortViews(t *testing.T) {
	const src = `CREATE VIEW v AS
SELECT category.name AS category,
  listagg(concat(a.x, ' ', a.y), ', ')
    WITHIN GROUP (ORDER BY a.x, a.y) AS xs
FROM category
LEFT JOIN film_category ON category.category_id = film_category.category_id
JOIN (
  SELECT y FROM a
) a ON a.y = category.y
GROUP BY category.name;
`
	const want = `CREATE VIEW v AS
SELECT cat.name AS category,
  STRING_AGG(concat(a.x, ' ', a.y), ', ' ORDER BY a.x, a.y) AS xs
FROM {ds}.category cat
LEFT JOIN {ds}.film_category ON cat.category_id = film_category.category_id
JOIN (
  SELECT y FROM {ds}.a
) a ON a.y = cat.y
GROUP BY cat.name;
`
	require.Equal(t, want, portViews(src))
}

func TestParseRow(t *testing.T) {
	testCases := []struct {
		in   string
		want string // As JSON. Empty means an error.
	}{
		{in: `(1, -2.50, NULL, true)`, want: `{"a":1,"b":-2.50,"d":true}`},
		{in: `('a, (b)', '', 'O\'Brien \\', 'ü')`, want: `{"a":"a, (b)","b":"","c":"O'Brien \\","d":"ü"}`},
		{
			in:   `(X'00FF', TIMESTAMP_NTZ'2006-02-15 04:34:33', split('x y,z', ','), 1)`,
			want: `{"a":"AP8=","b":"2006-02-15 04:34:33","c":["x y","z"],"d":1}`,
		},
		{in: `(1, 2, 3)`},
		{in: `(1, 2, 3, 4, 5)`},
		{in: `(1, 2, 3, now())`},
		{in: `(1, 2, 3, 4`},
		{in: `(1, 2, 3, X'0')`},
	}
	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := parseRow([]string{"a", "b", "c", "d"}, tc.in)
			if tc.want == "" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

// gunzip returns the decompressed form of b.
func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(b))
	require.NoError(t, err)
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	return got
}
