package explore

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/record"
)

type previewMode int

const (
	previewTable previewMode = iota
	previewFind
	previewCopy
)

// The event loop owns the buffer. Replies from an earlier preview, even
// another query on the same table, carry a different buffer pointer.
// The cursor and search hits use display order. Rows and formatted cells
// stay in fetch order, so sorting doesn't move or rewrite any data.
type previewBuffer struct {
	err                          error
	query, copyTarget            string
	grid                         previewGrid
	meta                         record.Meta
	rows                         []record.Record
	order                        []int
	matches                      []int
	row, col                     int
	top, page                    int
	frozen, hints                int
	sortCol                      int
	mode                         previewMode
	valueOffset                  int
	done, descending, inspecting bool
	waiting                      bool
}

// At the cap the writer can't send more rows, even while it shuts down.
func (p *previewBuffer) loading(limit int) bool {
	return p.err == nil && !p.done && len(p.rows) < limit
}

func (p *previewBuffer) appendRows(pr *output.Printing, batch previewRowsAppendedMsg, limit int) {
	start := len(p.rows)
	p.rows = append(p.rows, batch.rows...)
	p.done = batch.done
	if !p.loading(limit) {
		p.waiting = false
	}
	if p.done && len(p.rows) == 0 && p.mode == previewCopy {
		p.mode = previewTable
	}
	if p.query == "" || len(batch.rows) == 0 {
		return
	}
	// Don't let a late first match change what the user is inspecting or copying.
	hadMatches := len(p.matches) > 0
	p.find(pr, start)
	if !hadMatches && len(p.matches) > 0 && !p.inspecting && p.mode != previewCopy {
		p.selectMatch(p.matches[0])
	}
}

func (p *previewBuffer) sourceRow(row int) int {
	if p.order != nil {
		return p.order[row]
	}
	return row
}

func (p *previewBuffer) back() bool {
	switch {
	case p.inspecting:
		p.inspecting = false
	case p.query != "":
		p.query, p.matches = "", nil
	default:
		return false
	}
	return true
}

func (m *Model) pressPreview(msg tea.KeyPressMsg) {
	p, k := m.preview, m.keys
	if p.err != nil {
		return
	}
	// Capture both shortcuts before the first batch arrives. Otherwise
	// a search for "quiet" quits, and the r in c r t reruns the query.
	switch {
	case key.Matches(msg, k.Filter) && !p.inspecting:
		p.mode, p.query, p.matches = previewFind, "", nil
		return
	case key.Matches(msg, k.CopyData) && (!p.done || len(p.rows) > 0):
		p.mode, p.copyTarget = previewCopy, ""
		return
	case len(p.rows) == 0 || len(p.meta) == 0:
		return
	case key.Matches(msg, k.Enter, k.Space):
		p.inspecting = !p.inspecting
		p.valueOffset = 0
	case p.inspecting:
		p.valueOffset = moveRow(msg, k, p.valueOffset, p.page, math.MaxInt)
	case key.Matches(msg, k.Left):
		p.col = max(0, p.col-1)
	case key.Matches(msg, k.Right):
		p.col = min(len(p.meta)-1, p.col+1)
	case key.Matches(msg, k.Freeze):
		p.frozen = int(msg.String()[0] - '0')
		p.col = min(p.frozen, len(p.meta)-1)
	case key.Matches(msg, k.Types):
		p.hints = (p.hints + 1) % 3
		p.grid = previewGrid{}
	case key.Matches(msg, k.Asc, k.Desc, k.Unsort):
		if !m.previewReady() {
			return
		}
		if key.Matches(msg, k.Unsort) {
			p.order = nil
			p.row, p.top = 0, 0
		} else {
			p.sort(key.Matches(msg, k.Desc))
		}
		p.find(m.cfg.Pr, 0)
	case key.Matches(msg, k.Next, k.Previous):
		p.nextMatch(key.Matches(msg, k.Previous))
	default:
		p.row = moveRow(msg, k, p.row, p.page, len(p.rows)-1)
	}
}

// Column copies and sorted row indices need the whole preview.
func (m *Model) previewReady() bool {
	m.preview.waiting = m.preview.loading(m.cfg.PreviewRows)
	return !m.preview.waiting
}

func moveRow(msg tea.KeyPressMsg, k keyMap, row, page, last int) int {
	switch {
	case key.Matches(msg, k.Up):
		return max(0, row-1)
	case key.Matches(msg, k.Down):
		return row + min(1, last-row)
	case key.Matches(msg, k.Top):
		return 0
	case key.Matches(msg, k.Bottom):
		return last
	case msg.Code == tea.KeyPgUp:
		return max(0, row-page)
	case msg.Code == tea.KeyPgDown:
		return row + min(page, last-row)
	}
	return row
}

func (p *previewBuffer) editFind(pr *output.Printing, msg tea.KeyPressMsg) {
	switch msg.Code {
	case tea.KeyEnter:
		p.mode = previewTable
		return
	case tea.KeyEscape:
		p.mode, p.query, p.matches = previewTable, "", nil
		return
	case tea.KeyBackspace:
		_, n := utf8.DecodeLastRuneInString(p.query)
		p.setQuery(pr, p.query[:len(p.query)-n])
	default:
		if msg.Text != "" {
			p.setQuery(pr, p.query+msg.Text)
		}
	}
}

func (p *previewBuffer) setQuery(pr *output.Printing, query string) {
	p.query = query
	p.find(pr, 0)
	if len(p.matches) > 0 {
		p.selectMatch(p.matches[0])
	}
}

// Search only newly appended rows unless the query or display order changed.
func (p *previewBuffer) find(pr *output.Printing, start int) {
	if start == 0 {
		p.matches = p.matches[:0]
	}
	if p.query == "" {
		return
	}
	p.format(pr)
	needle := strings.ToLower(p.query)
	for i := start; i < len(p.rows); i++ {
		displayed := p.grid.rows[p.sourceRow(i)]
		for j := range p.meta {
			// The grid can show a configured date format or a clipped value.
			// Match both representations, counting a cell at most once.
			if strings.Contains(strings.ToLower(p.value(i, j)), needle) ||
				strings.Contains(strings.ToLower(ansi.Strip(displayed[j])), needle) {
				p.matches = append(p.matches, i*len(p.meta)+j)
			}
		}
	}
}

func (p *previewBuffer) matchIndex() (int, bool) {
	return slices.BinarySearch(p.matches, p.row*len(p.meta)+p.col)
}

func (p *previewBuffer) nextMatch(backwards bool) {
	n := len(p.matches)
	if n == 0 {
		return
	}
	i, hit := p.matchIndex()
	if backwards {
		i--
	} else if hit {
		i++
	}
	p.selectMatch(p.matches[(i+n)%n])
}

func (p *previewBuffer) selectMatch(pos int) {
	p.row, p.col = pos/len(p.meta), pos%len(p.meta)
}
