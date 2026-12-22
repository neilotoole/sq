package explore

import (
	"encoding/base64"
	"fmt"
	"math"
	"strconv"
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

// Above 2^53, the shortest round-trip spelling can look smaller than
// an adjacent integer even though the stored number is larger.
func previewFloat(v float64) string {
	if math.Abs(v) >= 1<<53 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return stringz.FormatFloat(v)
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
		return previewFloat(v)
	case time.Time:
		switch p.meta[col].Kind() { //nolint:exhaustive
		case kind.Date:
			return v.Format(time.DateOnly)
		case kind.Time:
			return previewTime(v, p.meta[col].DatabaseTypeName())
		default:
			// RFC 3339 only supports whole minutes in the offset.
			// Switch to UTC when rounding would change the instant.
			if _, offset := v.Zone(); offset%60 != 0 {
				v = v.UTC()
			}
			return v.Format(time.RFC3339Nano)
		}
	default:
		return fmt.Sprint(v)
	}
}

func previewTime(v time.Time, dbType string) string {
	value := v.Format("15:04:05.999999999")
	// DuckDB represents 24:00:00 as midnight on the following day.
	if v.Year() == 1 && v.YearDay() == 2 && value == "00:00:00" {
		value = "24:00:00"
	}
	if !strings.EqualFold(dbType, "TIMETZ") && !strings.EqualFold(dbType, "TIME WITH TIME ZONE") {
		return value
	}
	// The zone can include seconds, even for offsets under a minute.
	_, offset := v.Zone()
	sign := "+"
	if offset < 0 {
		sign, offset = "-", -offset
	}
	value += fmt.Sprintf("%s%02d:%02d", sign, offset/3600, offset/60%60)
	if offset%60 != 0 {
		value += fmt.Sprintf(":%02d", offset%60)
	}
	return value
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
	if len(p.rows) == 0 || len(p.meta) == 0 {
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
	if p.copyTarget == "column" && !m.previewReady() {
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
