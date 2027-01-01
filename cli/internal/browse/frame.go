// Package browse provides the two-pane layout and text styles shared by
// sq explore and sq config theme browse.
package browse

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

const (
	// maxGap and minGap bound the number of columns between the list and the
	// preview, with the rule in the middle (or a column left of it, for an
	// even gap). The gap shrinks from maxGap to leave the preview at least
	// minPreview columns, or more if requested by MinPreviewWidth.
	maxGap, minGap = 8, 3
	minPreview     = 56

	// rightMargin is the number of columns kept empty at the right edge, so
	// that wrapped and cut lines don't touch it.
	rightMargin = 2

	// minNoticeGap is the fewest columns between the help line's keys and a
	// notice, when the notice is in the help line.
	minNoticeGap = 3
)

// Frame draws a list and the selected item's preview, with a footer
// for the keys, an optional status and a one-line notice.
type Frame struct {
	Pr              *output.Printing
	Preview         func(width, height int) []string
	ShortHelp       map[string]string
	Header, Title   string
	TitleSuffix     string // Keep this visible when truncating a long title.
	Notice, Status  string
	Keys            []key.Binding
	Width, Height   int
	MinPreviewWidth int          // Preferred width. Hide the list below it when the preview has focus.
	NoticeShade     colorz.Color // Background of a notice in the row above the help line, if not zero.
	PreviewFocused  bool
}

// NameLimit leaves at least half the available columns for the preview.
func (m Frame) NameLimit() int {
	return max((m.Width-minGap-rightMargin)/2-4, 8)
}

func (m Frame) title(width int) string {
	if m.TitleSuffix == "" {
		return m.Pr.Header.Sprint(ansi.Truncate(m.Title, width, "…"))
	}

	const sep = " · "
	space := width - ansi.StringWidth(m.TitleSuffix) - ansi.StringWidth(sep)
	if space < 4 {
		return m.Pr.Header.Sprint(ansi.Truncate(m.TitleSuffix, width, "…"))
	}
	return m.Pr.Header.Sprint(ansi.Truncate(m.Title, space, "…") + sep + m.TitleSuffix)
}

// Content returns the screen content. isItem, if supplied, distinguishes
// selectable items from group headings when counting the rows out of view.
// offset remembers the first visible row between frames.
func (m Frame) Content(all []string, isItem []bool, cursorRow int, offset *int) string {
	return m.Layout(all, isItem, cursorRow, offset).WithNotice(m.Notice)
}

// Layout holds the rendered panes so a changing notice doesn't require
// measuring and styling every row in the list again.
type Layout struct {
	body    string
	frame   Frame
	helpPad int
}

// Layout renders the list and preview, leaving the footer for WithNotice.
func (m Frame) Layout(all []string, isItem []bool, cursorRow int, offset *int) Layout {
	if m.Width <= 0 || m.Height <= 0 {
		return Layout{}
	}
	pr := m.Pr
	listHeader := m.Header

	// Padding rows: above the headers, under them, and above the help line.
	// Drop them, in this order, to leave the list at least three rows.
	topPad, headPad, helpPad := 1, 1, 2
	body := func() int { return m.Height - 2 - topPad - headPad - helpPad }
	for _, p := range []*int{&helpPad, &topPad, &headPad, &helpPad} {
		if body() >= 3 || *p == 0 {
			continue
		}
		*p--
	}
	bodyHeight := max(body(), 1)

	// The width comes from every row, including the widest possible "more"
	// row, not only the visible ones, so the divider doesn't move as the list
	// scrolls.
	listWidth := max(ansi.StringWidth(listHeader), ansi.StringWidth(fmt.Sprintf("↑ %d more", len(all)))) + 2
	for _, line := range all {
		listWidth = max(listWidth, ansi.StringWidth(line))
	}
	list := m.scroll(all, isItem, cursorRow, bodyHeight, offset)

	gap := maxGap
	preferred := max(minPreview, m.MinPreviewWidth)
	for gap > minGap && m.Width-listWidth-gap-rightMargin < preferred {
		gap--
	}
	avail := m.Width - listWidth - gap - rightMargin

	pad := func(s string) string {
		return s + strings.Repeat(" ", max(listWidth-ansi.StringWidth(s), 0))
	}
	rows := make([]string, 0, m.Height)
	rows = append(rows, make([]string, topPad)...)

	switch {
	case avail < max(10, m.MinPreviewWidth) && m.PreviewFocused:
		avail = max(m.Width-rightMargin, 1)
		rows = append(rows, m.title(avail))
		rows = append(rows, make([]string, headPad)...)
		preview := m.Preview(avail, bodyHeight)
		rows = append(rows, preview...)
		rows = append(rows, make([]string, bodyHeight-len(preview))...)
	case avail < 10:
		// No room for the preview.
		rows = append(rows, "  "+pr.Header.Sprint(listHeader))
		rows = append(rows, make([]string, headPad)...)
		rows = append(rows, list...)
		rows = append(rows, make([]string, bodyHeight-len(list))...)
	default:
		preview := m.Preview(avail, bodyHeight)
		left := (gap - 1) / 2
		rule := strings.Repeat(" ", left) + pr.Muted.Sprint("│") + strings.Repeat(" ", gap-1-left)
		noRule := strings.Repeat(" ", gap)
		title := m.title(avail)

		// The rule runs from the header row to the end of the longer pane.
		rows = append(rows, pad("  "+pr.Header.Sprint(listHeader))+rule+title)
		if headPad > 0 {
			rows = append(rows, pad("")+rule)
		}
		ruled := max(len(list), len(preview))
		for i := range bodyHeight {
			var l, p string
			if i < len(list) {
				l = list[i]
			}
			if i < len(preview) {
				p = preview[i]
			}
			sep := noRule
			if i < ruled {
				sep = rule
			}
			rows = append(rows, pad(l)+sep+p)
		}
	}
	for i, row := range rows {
		rows[i] = ansi.Truncate(strings.TrimRight(row, " "), m.Width, "…")
	}
	if len(rows) >= m.Height {
		return Layout{body: strings.Join(rows[:m.Height], "\n")}
	}
	return Layout{frame: m, body: strings.Join(rows, "\n"), helpPad: helpPad}
}

// WithNotice returns the whole screen with the given notice in the footer.
func (l Layout) WithNotice(notice string) string {
	m, helpPad := l.frame, l.helpPad
	if m.Height == 0 {
		return l.body
	}
	m.Notice = notice
	// A notice goes above the help line so the keys stay visible.
	// In a window too short for that row, the help line shows it instead.
	helpRows := make([]string, helpPad+1)
	noticeAbove := helpPad > 0 && m.Notice != ""
	if noticeAbove {
		row := " " + ansi.Truncate(m.Notice, max(m.Width-rightMargin-1, 1), "…")
		if !m.NoticeShade.IsZero() {
			// The background has a column of padding on each side of the text.
			row = colorz.NewStyle(colorz.Spec{Bg: m.NoticeShade}).Sprint(row + " ")
		}
		helpRows[helpPad-1] = row
	}
	helpRows[helpPad] = m.helpLine(noticeAbove)
	for i, row := range helpRows {
		helpRows[i] = ansi.Truncate(strings.TrimRight(row, " "), m.Width, "…")
	}
	return l.body + "\n" + strings.Join(helpRows, "\n")
}

// scroll returns at most height rows of rows to show, scrolled so that the
// cursor's row is among them. If the list doesn't fit, a muted row at either
// end, such as "↓ 6 more", counts the items out of view that way, room
// permitting; isItem says which rows are items.
func (m Frame) scroll(rows []string, isItem []bool, cursorRow, height int, offset *int) []string {
	if len(rows) <= height {
		*offset = 0
		return rows
	}

	// Rows for the list itself: height, less a row for each indicator
	// shown. The indicators depend on the offset, and the offset on the
	// rows available, so settle them together. The cursor's row always
	// fits: an indicator is dropped before it.
	var top, bottom bool
	var inner int
	for range 4 {
		// A jump to the end frees the row used by the bottom indicator.
		// Fill that row now so the next frame keeps the same offset.
		*offset = min(*offset, len(rows)-max(height-1, 1))
		top = *offset > 0 && height >= 2
		inner = height
		if top {
			inner--
		}
		bottom = *offset+inner < len(rows) && inner >= 2
		if bottom {
			inner--
		}
		switch {
		case cursorRow < *offset:
			*offset = cursorRow
		case cursorRow >= *offset+inner:
			*offset = cursorRow - inner + 1
		default:
			return m.withIndicators(rows, isItem, *offset, inner, top, bottom)
		}
	}
	return m.withIndicators(rows, isItem, *offset, inner, top, bottom)
}

// withIndicators returns inner rows of rows from offset, with the "↑ N
// more" row if top, and the "↓ N more" row if bottom.
func (m Frame) withIndicators(rows []string, isItem []bool, offset, inner int, top, bottom bool) []string {
	count := func(from, to int) (n int) {
		if isItem == nil {
			return to - from
		}
		for _, item := range isItem[from:to] {
			if item {
				n++
			}
		}
		return n
	}
	end := min(offset+inner, len(rows))
	var out []string
	if top {
		out = append(out, "  "+m.Pr.Muted.Sprint(fmt.Sprintf("↑ %d more", count(0, offset))))
	}
	out = append(out, rows[offset:end]...)
	if bottom && end < len(rows) {
		out = append(out, "  "+m.Pr.Muted.Sprint(fmt.Sprintf("↓ %d more", count(end, len(rows)))))
	}
	return out
}

// helpLine returns the key help: each key in the normal text color, and
// what it does, muted, and Status if it fits. If noticeAbove is false, it
// shows the notice, if any, instead of the status.
func (m Frame) helpLine(noticeAbove bool) string {
	pr := m.Pr
	var sb strings.Builder
	sb.WriteString(" ")
	// The keys' full descriptions, or if they don't all fit, the short
	// ones, all together, so the line doesn't look half abbreviated.
	bindings := m.Keys
	keys := func(short bool, gap string) string {
		var kb strings.Builder
		for i, b := range bindings {
			if i > 0 {
				kb.WriteString(gap)
			}
			h := b.Help()
			desc := h.Desc
			if s, ok := m.ShortHelp[h.Key]; short && ok {
				desc = s
			}
			kb.WriteString(h.Key)
			if desc != "" {
				kb.WriteString(pr.Muted.Sprint(" " + desc))
			}
		}
		return kb.String()
	}
	// With a notice here, the short ones also leave it room.
	line := keys(false, "   ")
	need := 1 + ansi.StringWidth(line)
	if m.Notice != "" && !noticeAbove {
		need += minNoticeGap + ansi.StringWidth(m.Notice)
	}
	if need > m.Width-rightMargin {
		line = keys(true, "   ")
		if 1+ansi.StringWidth(line) > m.Width-rightMargin {
			line = keys(true, " ")
			// On very narrow screens leave room for help and quit.
			for len(bindings) > 2 && ansi.StringWidth(line)+1 > m.Width-rightMargin {
				i := len(bindings) - 3
				bindings = append(bindings[:i:i], bindings[i+1:]...)
				line = keys(true, " ")
			}
		}
	}
	sb.WriteString(line)
	// A notice is normally in the row above. If there's no room for that
	// row, it's right-aligned here at the margin, cut short if need be, so
	// that a failed reload doesn't look like nothing happened. Otherwise
	// the status is, if it fits with a few columns to spare: the keys
	// matter more.
	used := ansi.StringWidth(sb.String())
	if m.Notice != "" && !noticeAbove {
		if avail := m.Width - rightMargin - used - minNoticeGap; avail > 0 {
			notice := ansi.Truncate(m.Notice, avail, "…")
			sb.WriteString(strings.Repeat(" ", m.Width-rightMargin-used-ansi.StringWidth(notice)) + notice)
		}
		return sb.String()
	}
	status := pr.Muted.Sprint(m.Status)
	if m.Status != "" {
		space := m.Width - rightMargin - used - ansi.StringWidth(status)
		if space >= 4 {
			sb.WriteString(strings.Repeat(" ", space) + status)
		}
	}
	return sb.String()
}
