package explore

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/neilotoole/sq/cli/internal/browse"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// Requests can overlap. Remember when each started, but only animate
// the one the user is looking at.
type loadProgress struct {
	source, table, rows time.Time
	start               time.Time
	tick                progressTick
	layout              *browse.Layout
}

// Closing the channel cancels a pending tick. A tick already delivered
// to Bubble Tea can only advance the timer that scheduled it.
type progressTick chan struct{}

func (m *Model) loading() (time.Time, string) {
	if m.tooSmall() || m.help || m.sources.selectedSource() == nil || m.namesErr != nil {
		return time.Time{}, ""
	}
	if p := m.preview; p != nil {
		if p.loading(m.cfg.PreviewRows) {
			return m.loads.rows, "Fetching rows"
		}
		return time.Time{}, ""
	}
	switch {
	case m.reloading:
		return m.loads.source, "Reloading tables"
	case !m.schema.loaded:
		return m.loads.source, "Listing tables"
	case m.focused == paneSources && m.overview == nil && m.overviewErr == nil:
		return m.loads.source, "Source overview"
	case m.schema.checkingFK():
		return m.loads.table, "Checking foreign key"
	case m.stopTable != nil:
		return m.loads.table, "Table metadata"
	default:
		return time.Time{}, ""
	}
}

// Schedule at most one tick, independently of the database jobs. In
// particular a reload can be waiting for an earlier query to release a grip.
func (m *Model) withProgress(cmd tea.Cmd) tea.Cmd {
	if !m.cfg.Progress {
		return cmd
	}
	start, _ := m.loading()
	if m.loads.tick != nil {
		if m.loads.start.Equal(start) {
			return cmd
		}
		close(m.loads.tick)
		m.loads.tick = nil
	}
	if start.IsZero() {
		return cmd
	}
	delay := max(0, m.cfg.ProgressDelay) - time.Since(start)
	if delay <= 0 {
		delay = progress.RedrawInterval
	}
	tick := make(progressTick)
	m.loads.start, m.loads.tick = start, tick
	ctx := m.ctx
	return tea.Batch(cmd, func() tea.Msg {
		select {
		case <-ctx.Done():
		case <-tick:
		case <-time.After(delay):
			return tick
		}
		return nil
	})
}

func (m *Model) progressNotice(notice string) string {
	if m.loads.tick == nil {
		return notice
	}
	elapsed := time.Since(m.loads.start)
	if elapsed < m.cfg.ProgressDelay {
		return notice
	}

	_, label := m.loading()
	pr := m.cfg.Pr
	spinner := browse.Restyle(pr, pr.Progress.Filler, 0, 0)(progress.SpinnerFrame(elapsed))
	timer := browse.Restyle(pr, pr.Progress.Timer, 0, 0)(elapsed.Truncate(time.Second).String())
	msg := browse.Restyle(pr, pr.Progress.Message, 0, 0)(label)
	status := spinner + " " + msg + "  " + timer
	if notice == "" {
		return status + "  " + pr.Handle.Sprint(stringz.Printable(m.currentAddress()))
	}
	// Keep a prompt intact even when only the spinner fits alongside it.
	space := m.width - 3 - ansi.StringWidth(notice) - 3
	for _, s := range []string{status, spinner + " " + timer, spinner} {
		if ansi.StringWidth(s) <= space {
			return notice + "   " + s
		}
	}
	return notice
}
