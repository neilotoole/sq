package explore

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

func isNull(v any) bool {
	b, ok := v.([]byte)
	return v == nil || ok && b == nil
}

// value returns the full, unstyled value in display order. Only the terminal
// renderer replaces control characters or clips long values.
func (p *previewBuffer) value(row, col int) string {
	v := p.rows[p.sourceRow(row)][col]
	if isNull(v) {
		return "NULL"
	}
	switch v := v.(type) {
	case string:
		if p.meta[col].Kind() == kind.Bytes {
			return base64.StdEncoding.EncodeToString([]byte(v))
		}
		return v
	case []byte:
		return base64.StdEncoding.EncodeToString(v)
	case float64:
		return stringz.FormatFloat(v)
	case time.Time:
		switch p.meta[col].Kind() { //nolint:exhaustive
		case kind.Date:
			return v.Format(time.DateOnly)
		case kind.Time:
			return v.Format("15:04:05.999999999")
		default:
			return v.Format(time.RFC3339Nano)
		}
	default:
		return fmt.Sprint(v)
	}
}

// copyPreview collects a target and format before touching the clipboard.
func (m *Model) copyPreview(msg tea.KeyPressMsg) {
	p := m.preview
	if msg.Code == tea.KeyEscape {
		p.mode = previewTable
		return
	}
	if p.copyTarget == "" {
		switch msg.String() {
		case "v":
			p.copyTarget = "cell"
		case "r":
			p.copyTarget = "row"
		case "c":
			p.copyTarget = "column"
		}
		return
	}
	var sep byte
	var format string
	switch msg.String() {
	case "c":
		sep, format = ',', "CSV"
	case "t":
		sep, format = '\t', "TSV"
	case "enter":
		if p.copyTarget != "cell" {
			return
		}
		p.mode = previewTable
		m.copyText(p.value(p.row, p.col), "cell")
		return
	default:
		return
	}
	p.mode = previewTable
	m.copyText(p.delimited(sep), p.copyTarget+" as "+format)
}

func (p *previewBuffer) delimited(sep byte) string {
	first, last := p.row, p.row+1
	left, right := p.col, p.col+1
	switch p.copyTarget {
	case "row":
		left, right = 0, len(p.meta)
	case "column":
		first, last = 0, len(p.rows)
	}

	// encoding/csv writes a single empty field as a blank line, which
	// readers skip. Quote empty values and literal "NULL" explicitly.
	var b strings.Builder
	for i := first; i < last; i++ {
		if i > first {
			b.WriteByte('\n')
		}
		for j := left; j < right; j++ {
			if j > left {
				b.WriteByte(sep)
			}
			if isNull(p.rows[p.sourceRow(i)][j]) {
				b.WriteString("NULL")
				continue
			}
			v := p.value(i, j)
			if v == "" || v == "NULL" || strings.TrimSpace(v) != v || strings.ContainsAny(v, "\r\n\""+string(sep)) {
				b.WriteByte('"')
				b.WriteString(strings.ReplaceAll(v, "\"", "\"\""))
				b.WriteByte('"')
			} else {
				b.WriteString(v)
			}
		}
	}
	return b.String()
}
