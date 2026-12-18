package internal

import (
	"strconv"
	"strings"
	"unicode"
)

// lineEnd returns the number of columns to print and the trimmed final cell.
// Styles follow the order in which the terminal receives the cells, including
// changes that carry across columns and line breaks.
func (t *Table) lineEnd(line []string) (total int, last string) {
	var end int
	for i, text := range line {
		if n := t.scanCell(text); n > 0 {
			total, last, end = i+1, text, n
		}
	}
	if suffix := last[end:]; strings.IndexFunc(suffix, unicode.IsSpace) >= 0 {
		last = last[:end] + stripSpaces(suffix)
	}
	return total, last
}

// spaceStyle tracks the SGR attributes that make a space visible.
type spaceStyle uint8

const (
	background spaceStyle = 1 << iota
	inverse
	underline
	strike
	overline
)

// apply updates the style for one ANSI sequence.
func (style spaceStyle) apply(seq string) spaceStyle {
	if !strings.HasSuffix(seq, "m") {
		return style
	}
	params := seq[2 : len(seq)-1]
	for {
		param, rest, more := strings.Cut(params, ";")
		value, sub, colon := strings.Cut(param, ":")
		code, _ := strconv.Atoi(value) // An empty SGR parameter resets the style.
		switch code {
		case 0:
			style = 0
		case 4, 21:
			if sub == "0" {
				style &^= underline
			} else {
				style |= underline
			}
		case 24:
			style &^= underline
		case 7:
			style |= inverse
		case 27:
			style &^= inverse
		case 9:
			style |= strike
		case 29:
			style &^= strike
		case 53:
			style |= overline
		case 55:
			style &^= overline
		case 49:
			style &^= background
		case 38, 48, 58:
			if code == 48 {
				style |= background
			}
			if colon {
				break
			}
			// Skip the color index or RGB components. Their numeric
			// values can coincide with style codes.
			mode, args, _ := strings.Cut(rest, ";")
			if n, _ := strconv.Atoi(mode); n == 2 {
				_, args, _ = strings.Cut(args, ";")
				_, args, _ = strings.Cut(args, ";")
			}
			_, rest, more = strings.Cut(args, ";")
		default:
			if (code >= 40 && code <= 47) || (code >= 100 && code <= 107) {
				style |= background
			}
		}
		if !more {
			return style
		}
		params = rest
	}
}

// scanCell tracks the terminal style and returns the byte offset past which
// whitespace can be trimmed.
func (t *Table) scanCell(text string) int {
	if !strings.Contains(text, "\x1b") {
		if t.style == 0 {
			text = strings.TrimRightFunc(text, unicode.IsSpace)
		}
		return len(text)
	}
	end := 0
	for pos := 0; pos < len(text); {
		part := text[pos:]
		seq := ansi.FindString(part)
		if seq != "" {
			part, _, _ = strings.Cut(part, seq)
		}
		visible := part
		if t.style == 0 {
			visible = strings.TrimRightFunc(part, unicode.IsSpace)
		}
		if visible != "" {
			end = pos + len(visible)
		}
		if seq == "" {
			break
		}
		if !t.StripANSI {
			// Erase in Line acts at the cursor. Preserve all preceding
			// spacing and cursor movement, including a carriage return.
			if strings.HasSuffix(seq, "K") {
				end = pos + len(part) + len(seq)
			}
			t.style = t.style.apply(seq)
		}
		pos += len(part) + len(seq)
	}
	return end
}

// stripSpaces keeps the ANSI sequences in a trailing run of whitespace.
func stripSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
