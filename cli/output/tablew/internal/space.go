package internal

import (
	"strconv"
	"strings"
	"unicode"
)

// lineEnd returns the number of columns to print and the trimmed final cell.
// For multiline rows, track each column's style even when another column
// extends farther to the right on this line.
func lineEnd(columns [][]string, line int, styles []spaceStyle) (total int, last string) {
	for i := len(columns) - 1; i >= 0; i-- {
		text := columns[i][line]
		var style spaceStyle
		if styles != nil {
			style = styles[i]
		}
		end, next := style.scan(text)
		if styles != nil {
			styles[i] = next
		}
		if total == 0 && end > 0 {
			total, last = i+1, text
			if suffix := text[end:]; strings.IndexFunc(suffix, unicode.IsSpace) >= 0 {
				last = text[:end] + stripSpaces(suffix)
			}
			if styles == nil {
				break
			}
		}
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
		code, _ := strconv.Atoi(param) // An empty SGR parameter resets the style.
		switch code {
		case 0:
			style = 0
		case 4, 21:
			style |= underline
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
			// Skip the color index or RGB components. Their numeric
			// values can coincide with style codes.
			mode, args, _ := strings.Cut(rest, ";")
			if mode == "2" {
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

// scan returns the byte offset after the last visible character and the
// style that carries over to the next line of the cell.
func (style spaceStyle) scan(text string) (int, spaceStyle) {
	if !strings.Contains(text, "\x1b") {
		if style == 0 {
			text = strings.TrimRightFunc(text, unicode.IsSpace)
		}
		return len(text), style
	}
	end := 0
	for pos := 0; pos < len(text); {
		part := text[pos:]
		seq := ansi.FindString(part)
		if seq != "" {
			part, _, _ = strings.Cut(part, seq)
		}
		visible := part
		if style == 0 {
			visible = strings.TrimRightFunc(part, unicode.IsSpace)
		}
		if visible != "" {
			end = pos + len(visible)
		}
		if seq == "" {
			break
		}
		style = style.apply(seq)
		pos += len(part) + len(seq)
	}
	return end, style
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
