package diff

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// rowRange is a range of consecutive rows of a table. It's empty if count is
// zero.
type rowRange struct {
	// first is the number of the first row. Rows are numbered from 1, in the
	// order that the diff reads them.
	first int
	count int
}

// String returns the row number or numbers, e.g. "12" or "12-14".
func (r rowRange) String() string {
	if r.count == 1 {
		return strconv.Itoa(r.first)
	}
	return strconv.Itoa(r.first) + "-" + strconv.Itoa(r.first+r.count-1)
}

// hunkRowsComment returns the text that goes after the second "@@" of a hunk
// header, to say which rows of the left and right tables the hunk shows. The
// text includes its leading space. If the rows have the same numbers in both
// tables, they're given once:
//
//	@@ -27,7 +27,7 @@ row 12
//	@@ -27,7 +27,7 @@ rows 12-14
//
// Otherwise, each table's rows are given, or only one table's, if the hunk
// shows no row of the other:
//
//	@@ -27,7 +27,7 @@ row 12 left, 11 right
//	@@ -27,7 +27,12 @@ rows 12-14 left, 12-15 right
//	@@ -30,0 +31,5 @@ row 31 right
//
// It returns the empty string if both ranges are empty.
func hunkRowsComment(left, right rowRange) string {
	noun := " row "
	if left.count > 1 || right.count > 1 {
		noun = " rows "
	}

	switch {
	case left.count == 0 && right.count == 0:
		return ""
	case left == right:
		return noun + left.String()
	case right.count == 0:
		return noun + left.String() + " left"
	case left.count == 0:
		return noun + right.String() + " right"
	default:
		return noun + left.String() + " left, " + right.String() + " right"
	}
}

// cutHunkComment splits a hunk header line after its second "@@".
func cutHunkComment(line string) (header, comment string) {
	const closing = " @@"
	if i := strings.Index(line, closing); i >= 0 {
		i += len(closing)
		return line[:i], line[i:]
	}
	return line, ""
}

// rowLines maps the lines of a rendered document to the table rows in it.
type rowLines struct {
	// starts has the 0-based number of the first line of each row, and then
	// that of the first line after the last row.
	starts []int
	// offset is the number of table rows before the document's first row.
	offset int
}

// newRowLines returns the rowLines of body, whose row i is
// body[ends[i]:ends[i+1]]. A line belongs to the row that its first byte is
// in: in JSON, for example, the comma that the writer puts before a record is
// on the last line of the record before it, and so belongs to that one.
func newRowLines(body []byte, ends []int, offset int) rowLines {
	rl := rowLines{starts: make([]int, len(ends)), offset: offset}
	// A line starts at the beginning of body, and after each newline.
	var lines, pos int
	for i, end := range ends {
		if end > 0 {
			if pos == 0 {
				lines = 1
			}
			lines += bytes.Count(body[pos:end-1], []byte{'\n'})
			pos = end - 1
		}
		rl.starts[i] = lines
	}
	return rl
}

// rows returns the rows that have a line in the given range of lines, where
// line is 0-based. The range is empty if there are none, for example because
// the lines are all in the document's header.
func (rl rowLines) rows(line, count int) rowRange {
	if len(rl.starts) < 2 || count <= 0 {
		return rowRange{}
	}

	// The first row that ends after the range starts, and the first that
	// starts after the range ends.
	first, _ := slices.BinarySearch(rl.starts[1:], line+1)
	end, _ := slices.BinarySearch(rl.starts[:len(rl.starts)-1], line+count)
	if first >= end {
		return rowRange{}
	}
	return rowRange{first: rl.offset + first + 1, count: end - first}
}

// rowInBoth handles a hunk that only adds or only removes lines, with no
// context, so that only one side has lines in it. Arg rl is that side, and line
// and count are its lines. Arg other is the side without lines, and otherLine
// is the line that follows the hunk there. If the hunk's lines are only a part
// of one row, that row isn't added or removed: a line in it changed, such as
// an XML element that's left out because its value is NULL. Then rowInBoth
// returns the row of other that the hunk is in. Otherwise, it returns an empty
// range.
func (rl rowLines) rowInBoth(line, count int, other rowLines, otherLine int) rowRange {
	row := rl.rows(line, count)
	if row.count != 1 {
		return rowRange{}
	}

	// The lines next to the hunk are the same on both sides. So if one is in
	// the hunk's row, the same line of other is in the row to return.
	switch row {
	case rl.rows(line-1, 1):
		return other.rows(otherLine-1, 1)
	case rl.rows(line+count, 1):
		return other.rows(otherLine, 1)
	default:
		return rowRange{}
	}
}

// all returns all the rows in the document.
func (rl rowLines) all() rowRange {
	if len(rl.starts) < 2 {
		return rowRange{}
	}
	return rowRange{first: rl.offset + 1, count: len(rl.starts) - 1}
}

// addHunkRows adds the table rows that each hunk of unified shows to the
// hunk's header (see hunkRowsComment). Arg unified is a unified diff without
// its file headers, of the documents that left and right describe. The rest
// of unified, including the numbers in the hunk headers, isn't changed.
//
// A hunk shows a row if it has at least one line of it, as a changed line or
// as context. If it only has lines from one side, and they're a part of one
// row, it shows that row on both sides (see rowLines.rowInBoth). If a hunk has
// no line of any row, because it's all in the document's header, such as the
// column names of a Markdown table, or because the whole document is on one
// line, as in compact JSON, its rows are all the rows in the documents.
func addHunkRows(unified string, left, right rowLines) (string, error) {
	sb := &strings.Builder{}
	sb.Grow(len(unified) + len(unified)/8)

	// end1 and end2 are the 0-based numbers of the lines that follow the
	// previous hunk on each side.
	var end1, end2 int
	for unified != "" {
		header, rest, ok := strings.Cut(unified, "\n")
		if !ok {
			return "", errz.New("hunk header not found")
		}

		// Each line of a hunk's body starts with a space, "-", "+" or "\", so
		// "@@" at the start of a line is always the next hunk's header.
		body := rest
		if i := strings.Index(rest, "\n@@ "); i >= 0 {
			body = rest[:i+1]
		}
		unified = rest[len(body):]

		var start1 int
		if _, err := fmt.Sscanf(header, "@@ -%d", &start1); err != nil {
			return "", errz.Wrapf(err, "failed to parse hunk header: %s", header)
		}
		// The start is 1-based, or 0 for an empty document. The lines between
		// two hunks are the same on both sides, so the right side's start
		// follows from the left's. The header's own start for the right side
		// isn't used, because go-udiff gets it wrong after a hunk that has
		// unchanged lines between its changes.
		start1 = max(start1-1, 0)
		start2 := end2 + start1 - end1

		count1, count2 := countHunkLines(body)
		end1, end2 = start1+count1, start2+count2

		rows1, rows2 := left.rows(start1, count1), right.rows(start2, count2)
		switch {
		case count1 == 0:
			rows1 = right.rowInBoth(start2, count2, left, start1)
		case count2 == 0:
			rows2 = left.rowInBoth(start1, count1, right, start2)
		default:
		}
		if rows1.count == 0 && rows2.count == 0 {
			rows1, rows2 = left.all(), right.all()
		}

		sb.WriteString(header)
		sb.WriteString(hunkRowsComment(rows1, rows2))
		sb.WriteString("\n")
		sb.WriteString(body)
	}

	return sb.String(), nil
}

// countHunkLines returns the number of lines that a hunk's body has on the
// left and right sides.
func countHunkLines(body string) (left, right int) {
	for body != "" {
		switch body[0] {
		case '-':
			left++
		case '+':
			right++
		case ' ':
			left++
			right++
		default:
			// "\ No newline at end of file"
		}
		_, body, _ = strings.Cut(body, "\n")
	}
	return left, right
}
