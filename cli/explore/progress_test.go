package explore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func progressModel(t *testing.T) *Model {
	t.Helper()
	m := newTestModel(t)
	m.ctx = t.Context()
	m.cfg.Progress = true
	m.fetcher = &fakeFetcher{}
	m.previewFn = func(context.Context, func(any), string, string, int) {}
	return m
}

func TestProgress_Disabled(t *testing.T) {
	m := progressModel(t)
	m.cfg.Progress = false
	resize(m, 80, 24)
	require.Nil(t, m.loads.tick)
	require.Contains(t, m.content(), "Loading tables")
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
	press(m, "enter", "r")
	require.Nil(t, m.loads.tick)
	require.Contains(t, m.content(), "Loading rows")
	require.NotContains(t, m.content(), "Fetching rows")
}

func TestProgress_FilteredReload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, enabled := range []bool{false, true} {
			m := progressModel(t)
			m.cfg.Progress = enabled
			m.cfg.ProgressDelay = time.Second
			resize(m, 60, 12)
			m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
			press(m, "/", "t", "e", "s", "t", "enter", "R")
			require.Contains(t, m.content(), "Reloading @test")
			require.Equal(t, "test", m.filter())
			time.Sleep(time.Second)
			if enabled {
				require.Contains(t, m.content(), progress.SpinnerFrame(time.Second)+" Reloading")
			} else {
				require.Contains(t, m.content(), "Reloading @test")
			}
			press(m, "/", "backspace")
			require.Contains(t, m.content(), "/tes▏")
		}
	})
}

func TestProgress_ReloadThenMetadata(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := progressModel(t)
		m.cfg.ProgressDelay = time.Second
		resize(m, 60, 12)
		names := tableNamesLoadedMsg{handle: "@test", names: []string{"film"}}
		m.Update(names)
		press(m, "enter", "R")
		m.Update(names)
		require.Contains(t, m.content(), "Reloaded tables for @test")
		time.Sleep(time.Second)
		require.Contains(t, m.content(), progress.SpinnerFrame(time.Second)+" Table metadata  1s")
		m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "film", meta: &metadata.Table{Name: "film"}})
		require.NotContains(t, m.content(), "Table metadata")
		require.Contains(t, m.content(), "Reloaded tables for @test")
		press(m, "enter")
		require.NotContains(t, m.content(), "Reloaded tables")
	})
}

func TestProgress_Delay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := progressModel(t)
		m.cfg.ProgressDelay = 2 * time.Second
		start := time.Now()
		cmds := resize(m, 80, 24)().(tea.BatchMsg)
		require.NotContains(t, m.content(), "Listing tables")
		tick := cmds[1]()
		require.Equal(t, 2*time.Second, time.Since(start))
		_, next := m.Update(tick)
		first := m.content()
		require.Contains(t, first, progress.SpinnerFrame(2*time.Second)+" Listing tables  2s  @test")
		require.NotContains(t, first, "\x1b")
		_, next = m.Update(next())
		_, next = m.Update(next())
		require.Equal(t, m.cfg.ProgressDelay+2*progress.RedrawInterval, time.Since(start))
		require.NotEqual(t, first, m.content())

		// The overview and table list start together and can finish in either order.
		m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
		require.Contains(t, m.content(), "Source overview  2s")
		m.Update(sourceOverviewLoadedMsg{handle: "@test", meta: &metadata.Source{}})
		require.Nil(t, next(), "the outstanding timer was canceled")
		require.Nil(t, m.loads.tick)
		require.NotContains(t, m.content(), "Source overview")

		// A fast load should never show a spinner, even after its deadline passes.
		press(m, "R")
		m.Update(sourceOverviewLoadedMsg{handle: "@test", meta: &metadata.Source{}})
		m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
		time.Sleep(3 * time.Second)
		require.Nil(t, m.loads.tick)
		require.Contains(t, m.content(), "Reloaded tables for @test")
		require.NotContains(t, m.content(), progress.SpinnerFrame(3*time.Second))
	})
}

func TestProgress_SwitchAndReload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := progressModel(t)
		m.cfg.ProgressDelay = time.Second
		resize(m, 80, 24)
		first := m.loads.tick
		time.Sleep(time.Second)
		press(m, "j")
		require.NotContains(t, m.content(), "Listing tables")
		time.Sleep(time.Second)
		require.Contains(t, m.content(), "Listing tables  1s  @other")
		press(m, "k")
		_, cmd := m.Update(first)
		require.Nil(t, cmd)
		require.NotContains(t, m.content(), "Listing tables")
		m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"actor", "film"}})
		press(m, "enter")
		time.Sleep(time.Second)
		require.Contains(t, m.content(), "Table metadata  1s  @test.actor")
		press(m, "j")
		require.NotContains(t, m.content(), "Table metadata")
		time.Sleep(time.Second)
		require.Contains(t, m.content(), "Table metadata  1s  @test.film")
		m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "film", err: errors.New("view failed")})
		require.Nil(t, m.loads.tick, "hidden source overview shouldn't animate")
		require.Contains(t, m.content(), "view failed")
		press(m, "R")
		time.Sleep(time.Second)
		require.Contains(t, m.content(), "Reloading tables")
		m.Update(tableNamesLoadedMsg{handle: "@test", err: errors.New("reset failed")})
		require.Nil(t, m.loads.tick)
		require.Contains(t, m.content(), "reset failed")
	})
}

func TestProgress_Preview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := progressModel(t)
		m.cfg.PreviewRows = 2
		m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
		press(m, "enter")
		started := make(chan context.Context, 1)
		m.previewFn = func(ctx context.Context, _ func(any), _, _ string, _ int) {
			started <- ctx
			<-ctx.Done()
		}
		time.Sleep(time.Second)
		cmds := press(m, "r")().(tea.BatchMsg)
		go cmds[0]()
		ctx := <-started
		require.Contains(t, m.content(), "esc cancel")
		require.Contains(t, m.content(), "Fetching rows")
		press(m, "esc")
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.Nil(t, cmds[1]())
		require.Contains(t, m.content(), "Table metadata  1s")
		time.Sleep(time.Second)
		press(m, "r")
		time.Sleep(3 * time.Second)
		m.Update(previewMetaLoadedMsg{recMeta: record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: "title"}, "")}})
		m.Update(previewRowsAppendedMsg{rows: []record.Record{{"film"}}})
		require.Contains(t, m.content(), "1 row loaded")
		require.Contains(t, m.content(), "Fetching rows  3s")
		press(m, "/", "f")
		require.Contains(t, m.content(), "/f▏")
		require.Contains(t, m.content(), "Fetching rows")
		press(m, "esc", "c")
		require.Contains(t, m.content(), "v cell")
		m.Update(previewRowsAppendedMsg{rows: []record.Record{{"second"}}})
		require.Nil(t, m.loads.tick)
		require.Contains(t, m.content(), "limit reached")
		press(m, "esc", "r")
		m.Update(previewRowsAppendedMsg{done: true})
		require.Nil(t, m.loads.tick)
		press(m, "r")
		m.Update(previewErrMsg{err: errors.New("query failed")})
		require.Nil(t, m.loads.tick)
		require.Contains(t, m.content(), "query failed")
	})
}

func TestProgress_ResizePreview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := progressModel(t)
		resize(m, 80, 24)
		m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
		press(m, "enter", "r", "/", "f")
		buf, tick := m.preview, m.loads.tick
		require.NotNil(t, tick)
		resize(m, 42, 24)
		require.Nil(t, m.loads.tick)
		press(m, "i", "enter", "esc", "R")
		m.Update(tea.PasteMsg{Content: "ignored"})
		m.Update(previewMetaLoadedMsg{recMeta: record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: "title"}, "")}})
		m.Update(previewRowsAppendedMsg{rows: []record.Record{{"film"}}})
		require.Contains(t, m.content(), "Terminal too small")
		require.Nil(t, m.loads.tick)

		time.Sleep(3 * time.Second)
		resize(m, 60, 12)
		require.Same(t, buf, m.preview)
		require.Contains(t, m.content(), "film")
		require.Contains(t, m.content(), "/f▏")
		require.Contains(t, m.content(), "Fetching rows  3s")
		m.Update(tick)
		require.NotNil(t, m.loads.tick)
		resize(m, 80, 11)
		m.Update(previewRowsAppendedMsg{done: true})
		require.Nil(t, resize(m, 80, 24))
		require.Contains(t, m.content(), "1 row")
		require.Nil(t, m.loads.tick)
	})
}

func TestProgress_LargeSchema(t *testing.T) {
	m := progressModel(t)
	resize(m, 80, 24)
	m.cfg.Pr.EnableColor(true)
	names := make([]string, 5000)
	for i := range names {
		names[i] = fmt.Sprintf("table_%04d", i)
	}
	m.Update(tableNamesLoadedMsg{handle: "@test", names: names})
	press(m, "enter")
	require.Contains(t, ansi.Strip(m.content()), "table_* (5,000) ▸")
	require.Nil(t, m.loads.tick, "a group needs no metadata")
	press(m, "enter", "j")
	require.Equal(t, 5001, m.schema.visibleCount())
	require.Contains(t, ansi.Strip(m.content()), "Table metadata")
	panes := m.loads.layout
	require.NotNil(t, panes)
	m.Update(m.loads.tick)
	m.content()
	require.Same(t, panes, m.loads.layout)
	press(m, "G")
	require.Contains(t, ansi.Strip(m.content()), "@test.table_4999")
	require.NotSame(t, panes, m.loads.layout)
	for _, width := range []int{1, 14, 26, 60, 80} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		lines := strings.Split(m.content(), "\n")
		require.Len(t, lines, 12)
		for _, line := range lines {
			require.LessOrEqual(t, ansi.StringWidth(line), width)
		}
	}
	press(m, "esc")
	require.Nil(t, m.loads.tick)
	require.Nil(t, m.stopTable)
	require.Contains(t, ansi.Strip(m.content()), "▸ table_* (5,000) ▸")
}
