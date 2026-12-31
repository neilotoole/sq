package diff

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHunkRowsComment(t *testing.T) {
	testCases := []struct {
		name        string
		left, right rowRange
		want        string
	}{
		{name: "none"},
		{name: "same_row", left: rowRange{12, 1}, right: rowRange{12, 1}, want: " row 12"},
		{name: "same_rows", left: rowRange{12, 3}, right: rowRange{12, 3}, want: " rows 12-14"},
		{name: "different_row", left: rowRange{12, 1}, right: rowRange{11, 1}, want: " row 12 left, 11 right"},
		{name: "different_count", left: rowRange{12, 1}, right: rowRange{12, 2}, want: " rows 12 left, 12-13 right"},
		{name: "left_only", left: rowRange{12, 1}, right: rowRange{12, 0}, want: " row 12 left"},
		{name: "right_only", right: rowRange{30, 2}, want: " rows 30-31 right"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, hunkRowsComment(tc.left, tc.right))
		})
	}
}

func TestRowLines(t *testing.T) {
	// Row 1 is lines 1 and 2, and row 2 is lines 3 to 5. As in JSON, the first
	// newline and the comma are written with the row that follows them.
	const (
		header = "["
		rec1   = "\n1a\n1b"
		rec2   = ",\n2a\n2b\n2c"
		footer = "\n]\n"
	)
	ends := []int{
		len(header),
		len(header + rec1),
		len(header + rec1 + rec2),
	}
	rl := newRowLines([]byte(header+rec1+rec2+footer), ends, 10)
	require.Equal(t, []int{1, 3, 6}, rl.starts)
	require.Equal(t, rowRange{11, 2}, rl.all())

	testCases := []struct {
		name        string
		line, count int
		want        rowRange
	}{
		{name: "header", line: 0, count: 1},
		{name: "header_and_row", line: 0, count: 2, want: rowRange{11, 1}},
		{name: "last_line_of_row", line: 2, count: 1, want: rowRange{11, 1}},
		{name: "both_rows", line: 2, count: 2, want: rowRange{11, 2}},
		{name: "first_line_of_row", line: 3, count: 1, want: rowRange{12, 1}},
		{name: "row_and_footer", line: 5, count: 2, want: rowRange{12, 1}},
		{name: "footer", line: 6, count: 1},
		{name: "no_lines", line: 3, count: 0},
		{name: "all", line: 0, count: 7, want: rowRange{11, 2}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, rl.rows(tc.line, tc.count))
		})
	}

	t.Run("no_header", func(t *testing.T) {
		rl = newRowLines([]byte("a\nb\nc\n"), []int{0, 2, 6}, 0)
		require.Equal(t, []int{0, 1, 3}, rl.starts)
	})

	t.Run("no_document", func(t *testing.T) {
		rl = newRowLines(nil, nil, 5)
		require.Equal(t, rowRange{}, rl.rows(0, 1))
		require.Equal(t, rowRange{}, rl.all())
	})
}

func TestAddHunkRows(t *testing.T) {
	// Each document has a header line, and then two lines per row.
	left := rowLines{starts: []int{1, 3, 5, 7, 9}, offset: 20}
	right := rowLines{starts: []int{1, 3, 5, 7, 9, 11}, offset: 10}

	testCases := []struct {
		name     string
		in, want string
		wantErr  bool
	}{
		{
			// The second header's right start, 99, isn't used.
			name: "later_hunk",
			in:   "@@ -2 +2,3 @@\n-a\n+b\n+c\n+d\n@@ -8,2 +99,2 @@\n e\n-f\n+g\n",
			want: "@@ -2 +2,3 @@ rows 21 left, 11-12 right\n-a\n+b\n+c\n+d\n" +
				"@@ -8,2 +99,2 @@ row 24 left, 15 right\n e\n-f\n+g\n",
		},
		{
			name: "header_only",
			in:   "@@ -1 +1 @@\n-a\n+b\n",
			want: "@@ -1 +1 @@ rows 21-24 left, 11-15 right\n-a\n+b\n",
		},
		{
			name: "no_newline_at_end",
			in:   "@@ -2 +2 @@\n-a\n\\ No newline at end of file\n+b\n\\ No newline at end of file\n",
			want: "@@ -2 +2 @@ row 21 left, 11 right\n-a\n\\ No newline at end of file\n" +
				"+b\n\\ No newline at end of file\n",
		},
		{
			name: "data_like_header",
			in:   "@@ -2 +2 @@\n-@@ -1 +1 @@\n+@@ -2 +2 @@\n",
			want: "@@ -2 +2 @@ row 21 left, 11 right\n-@@ -1 +1 @@\n+@@ -2 +2 @@\n",
		},
		{
			// Only the right side has a line, but it's inside a row that both
			// sides have.
			name: "line_added_in_row",
			in:   "@@ -5 +5 @@\n+a\n",
			want: "@@ -5 +5 @@ row 22 left, 12 right\n+a\n",
		},
		{
			name: "line_removed_in_row",
			in:   "@@ -5 +5 @@\n-a\n",
			want: "@@ -5 +5 @@ row 22 left, 12 right\n-a\n",
		},
		{
			// The added line is the first line of the row, so only the line
			// after it is in the row too.
			name: "first_line_added_in_row",
			in:   "@@ -4 +4 @@\n+a\n",
			want: "@@ -4 +4 @@ row 22 left, 12 right\n+a\n",
		},
		{
			name: "row_added",
			in:   "@@ -4 +4,2 @@\n+a\n+b\n",
			want: "@@ -4 +4,2 @@ row 12 right\n+a\n+b\n",
		},
		{
			// The diff can match the first line of an added row with that of
			// the row after it. The added lines are then in two rows.
			name: "row_added_shifted",
			in:   "@@ -5 +5,2 @@\n+b\n+a\n",
			want: "@@ -5 +5,2 @@ rows 12-13 right\n+b\n+a\n",
		},
		{name: "not_a_header", in: "abc\n", wantErr: true},
		{name: "no_newline", in: "@@ -2 +2 @@", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := addHunkRows(tc.in, left, right)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
