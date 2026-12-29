package explore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	teatest "github.com/charmbracelet/x/exp/teatest/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func newTestModel(t *testing.T) *Model {
	t.Helper()
	srcs := mkSources("@test", "@other")
	m, err := NewModel(Config{FocusedSrc: srcs[0], Active: srcs[0], Sources: srcs})
	require.NoError(t, err)
	m.sendFn = func(msg tea.Msg) { m.Update(msg) }
	resize(m, 80, 24)
	return m
}

func resize(m *Model, width, height int) tea.Cmd {
	_, cmd := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return cmd
}

func press(m *Model, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		msg := tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "backspace":
			msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
		case "tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab}
		case "shift+tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
		case "right":
			msg = tea.KeyPressMsg{Code: tea.KeyRight}
		case "left":
			msg = tea.KeyPressMsg{Code: tea.KeyLeft}
		case "ctrl+c":
			msg = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
		}
		_, cmd = m.Update(msg)
	}
	return cmd
}

func TestModel_Quit(t *testing.T) {
	for _, msg := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}, {Code: 'c', Mod: tea.ModCtrl}} {
		m := newTestModel(t)
		tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(80, 24))
		teatest.WaitFor(t, tm.Output(), func(out []byte) bool {
			return bytes.Contains(out, []byte("@test"))
		}, teatest.WithDuration(2*time.Second))
		tm.Send(msg)
		tm.WaitFinished(t, teatest.WithFinalTimeout(2*time.Second))
	}
}

func TestModel_Navigation(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"actor", "film"}})
	require.Contains(t, m.content(), "▸ @test*")
	require.Contains(t, m.content(), "@other")
	require.Contains(t, m.content(), "TABLES AND VIEWS (2)")
	for _, tc := range []struct {
		key  string
		pane paneID
	}{
		{"tab", paneSchema},
		{"tab", paneDetail},
		{"tab", paneSources},
		{"shift+tab", paneDetail},
		{"h", paneSchema},
		{"left", paneSources},
		{"l", paneSchema},
		{"right", paneDetail},
		{"esc", paneSchema},
		{"esc", paneSources},
	} {
		press(m, tc.key)
		require.Equal(t, tc.pane, m.focused, tc.key)
	}
	press(m, "j")
	require.Contains(t, m.content(), "▸ @other")
	require.Contains(t, m.content(), "@test*")
	require.NotContains(t, m.content(), "film")
	press(m, "k")
	require.Equal(t, "@test", m.currentAddress())
}

func TestModel_LaunchOnTable(t *testing.T) {
	srcs := mkSources("@x")
	m, err := NewModel(Config{FocusedSrc: srcs[0], Sources: srcs, FocusedTable: "film"})
	require.NoError(t, err)
	m.fetcher = &fakeFetcher{tableNames: map[string][]string{"@x": {"actor", "film"}}}
	require.Nil(t, m.Init())
	require.Empty(t, m.content(), "wait for the initial window size")
	require.Nil(t, resize(m, 59, 24), "wait to load the source until the browser fits")
	require.Contains(t, m.content(), "Terminal too small")
	require.Contains(t, m.content(), "59 × 24")
	require.Contains(t, m.content(), "60 × 12")
	require.Contains(t, m.content(), "Resize to continue")
	require.Contains(t, m.content(), "q quit")
	require.Nil(t, resize(m, 80, 11))
	require.Contains(t, m.content(), "80 × 11")
	var load tea.Cmd
	for _, cmd := range resize(m, 60, 12)().(tea.BatchMsg) {
		if _, next := m.Update(cmd()); next != nil {
			load = next
		}
	}
	require.NotNil(t, load)
	require.Contains(t, m.content(), "▸ film")
	require.Equal(t, "@x.film", m.currentAddress())
	require.Nil(t, press(m, "enter"), "don't duplicate an in-flight metadata request")
	m.Update(load())
	require.Contains(t, m.content(), "Rows:")
	m.Update(sourceOverviewLoadedMsg{handle: "@x", meta: &metadata.Source{DBProduct: "late"}})
	require.NotContains(t, m.content(), "late")
	require.Equal(t, "@x.film", m.currentAddress())
}

func TestModel_ResizeFilterAndHelp(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"actor", "film"}})
	press(m, "enter", "/", "f")
	require.Equal(t, "@test.film", m.currentAddress())
	resize(m, 59, 12)
	press(m, "esc", "g", "R", "enter", "?")
	require.NotContains(t, m.content(), "film")
	resize(m, 60, 12)
	require.Contains(t, m.content(), "▸ film")
	require.Contains(t, m.content(), "/f▏")

	press(m, "enter", "?")
	require.Contains(t, m.content(), "KEYS")
	resize(m, 60, 11)
	require.Contains(t, m.content(), "Terminal too small")
	press(m, "?")
	resize(m, 80, 24)
	require.Contains(t, m.content(), "KEYS")
}

func TestModel_ResizeQuit(t *testing.T) {
	for _, key := range []string{"q", "ctrl+c"} {
		m := widePreview(t)
		press(m, "/", "t")
		resize(m, 1, 1)
		cmd := press(m, key)
		require.NotNil(t, cmd)
		require.IsType(t, tea.QuitMsg{}, cmd())
	}
}

func TestModel_InspectorFollowsCursor(t *testing.T) {
	m := newTestModel(t)
	m.fetcher = &fakeFetcher{}
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"actor", "film"}})
	cmd := press(m, "enter")
	require.NotNil(t, cmd)
	require.Equal(t, "@test.actor", m.currentAddress())
	require.Contains(t, m.content(), "Loading")
	press(m, " ")
	require.NotNil(t, press(m, "j"))
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "actor", meta: &metadata.Table{
		Name: "actor", Columns: []*metadata.Column{{Name: "actor_id", PrimaryKey: true, BaseType: "int"}},
	}})
	require.Equal(t, "film", m.schema.selectedTable().tableName, "expansion above cursor preserves selection")
	require.NotContains(t, m.content(), "actor_id")
	press(m, "g")
	require.Contains(t, m.content(), "actor_id")
	require.Contains(t, m.content(), "PK")
	press(m, "j", "enter", "j")
	require.Contains(t, m.content(), "Position:")
	require.Contains(t, m.content(), "Base type:")
	require.Contains(t, m.content(), "@test.actor.actor_id")
	require.Equal(t, "@test.actor", m.currentAddress())
}

type slowFetcher struct {
	fakeFetcher
	started chan context.Context
	release chan struct{}
}

func (f *slowFetcher) FetchTableMeta(ctx context.Context, _, name string) (*metadata.Table, error) {
	f.started <- ctx
	<-f.release // Simulate a driver still working after cancellation.
	return &metadata.Table{Name: name}, nil
}

func TestModel_CancelTableLoads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestModel(t)
		f := &slowFetcher{started: make(chan context.Context, 3), release: make(chan struct{})}
		m.fetcher = f
		m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"actor", "film"}})
		run := func(key string) <-chan tea.Msg {
			cmd := press(m, key)
			require.NotNil(t, cmd)
			reply := make(chan tea.Msg, 1)
			go func() { reply <- cmd() }()
			return reply
		}
		first := run("enter")
		ctx := <-f.started
		skipped := run("j")
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		synctest.Wait()
		require.Empty(t, f.started, "only one table query may run at a time")
		latest := run("k")
		require.Nil(t, <-skipped, "skip canceled requests in the queue")
		close(f.release)
		m.Update(<-first)
		require.Nil(t, m.schema.table("actor").tableMeta, "ignore a stale reply for the same table")
		m.Update(<-latest)
		require.NotNil(t, m.schema.table("actor").tableMeta)
		require.Len(t, f.started, 1)
	})
}

func TestModel_Filter(t *testing.T) {
	m := newTestModel(t)
	press(m, "/", "o")
	require.Contains(t, m.content(), "@other")
	require.NotContains(t, m.content(), "@test")
	require.Equal(t, "@other", m.currentAddress())
	press(m, "文", "backspace", "enter")
	require.Equal(t, "o", m.filter())
	press(m, "esc")
	require.Equal(t, "@other", m.currentAddress())
	m.Update(tableNamesLoadedMsg{handle: "@other", names: []string{"actor", "film"}})
	press(m, "enter", "/", "F", "enter")
	require.Equal(t, "@other.film", m.currentAddress())
	require.NotContains(t, m.content(), "actor")
	press(m, "esc")
	require.Equal(t, "@other.film", m.currentAddress())
	require.Contains(t, m.content(), "actor")
	press(m, "/", "z", "enter", "j", "enter")
	require.Empty(t, m.currentAddress())
	require.Contains(t, m.content(), "No matches")
	press(m, "esc", "esc", "/", "z", "enter", "j", "enter")
	require.Nil(t, m.sources.selectedSource())
	require.Empty(t, m.currentAddress())
	require.Equal(t, "@other", m.focusedSrc.Handle)
}

func TestModel_ReloadAndErrors(t *testing.T) {
	m := newTestModel(t)
	f := &fakeFetcher{tableNames: map[string][]string{"@test": {"a", "b"}}}
	m.fetcher = f
	m.Update(tableNamesLoadedMsg{handle: "@test", err: errors.New("connection refused")})
	m.Update(sourceOverviewLoadedMsg{handle: "@test", meta: &metadata.Source{}})
	require.Contains(t, m.content(), "connection refused")
	m.Update(tableNamesLoadedMsg{handle: "@test", names: f.tableNames["@test"]})
	require.NotContains(t, m.content(), "connection refused")
	old := press(m, "enter", "j")
	require.NotNil(t, old)
	f.tableNames["@test"] = []string{"b", "c"}
	cmd := press(m, "R")
	require.NotNil(t, cmd)
	m.previewFn = func(context.Context, func(any), string, string, int) {}
	require.Nil(t, press(m, "r"), "wait for the new schema before previewing")
	for _, sub := range cmd().(tea.BatchMsg) {
		m.Update(sub())
	}
	m.Update(old())
	require.Equal(t, "@test.b", m.currentAddress())
	require.Contains(t, m.content(), "▸ b")
	require.Contains(t, m.content(), "  c")
	require.Nil(t, m.schema.table("b").tableMeta)
	m.Update(tableNamesLoadedMsg{handle: "@other", err: errors.New("stale")})
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "c", err: errors.New("stale")})
	require.NotContains(t, m.content(), "stale")
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "b", err: errors.New("missing table")})
	require.Contains(t, m.content(), "missing table")
}

// scrubbing gives m's Printing a scrubber that masks values.
func scrubbing(m *Model, values ...string) {
	m.cfg.Pr.Scrubber = &secret.Scrubber{}
	m.cfg.Pr.Scrubber.Add(values...)
}

func TestModel_NoticeScrubbed(t *testing.T) {
	m := newTestModel(t)
	scrubbing(m, "hunter2pass")
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"film"}})
	m.schema.pending = &fkTarget{table: m.schema.table("film"), incoming: &metadata.ForeignKey{}}
	m.Update(tableMetaLoadedMsg{handle: "@test", tableName: "film", err: errors.New("bad hunter2pass")})
	require.Contains(t, m.notice, "! bad xxxxx")
	require.NotContains(t, m.notice, "hunter2pass")
}

func TestModel_Preview(t *testing.T) {
	m := newTestModel(t)
	m.cfg.PreviewRows = 50
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"actor", "film"}})
	m.previewFn = func(_ context.Context, send func(any), handle, table string, n int) {
		require.Equal(t, "@test", handle)
		require.Equal(t, "actor", table)
		require.Equal(t, 50, n)
		send(previewMetaLoadedMsg{recMeta: record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: "name"}, "")}})
		var rows []record.Record
		for i := 1; i <= 50; i++ {
			rows = append(rows, record.Record{fmt.Sprintf("row-%02d", i)})
		}
		send(previewRowsAppendedMsg{rows: rows, done: true})
	}
	cmd := press(m, "enter", "r")
	require.NotNil(t, cmd)
	require.Equal(t, paneDetail, m.focused)
	cmd()
	require.Contains(t, m.content(), "row-01")
	require.NotContains(t, m.content(), "row-50")
	press(m, "G")
	require.Contains(t, m.content(), "name")
	require.Contains(t, m.content(), "row-50")
	old := m.preview
	press(m, "r")
	for _, msg := range []any{
		previewMetaLoadedMsg{recMeta: old.meta},
		previewRowsAppendedMsg{rows: old.rows, done: true},
		previewErrMsg{err: errors.New("stale")},
	} {
		m.Update(previewReply{buf: old, msg: msg})
	}
	require.Empty(t, m.preview.meta)
	require.Empty(t, m.preview.rows)
	require.NoError(t, m.preview.err)
	press(m, "esc", "j")
	require.Nil(t, m.preview)
	require.Equal(t, "@test.film", m.currentAddress())
}

func TestModel_QuotedAddress(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"odd name"}})
	press(m, "enter")
	require.Equal(t, `@test."odd name"`, m.currentAddress())
	require.Contains(t, m.content(), `@test."odd name"`)
}

func TestModel_HelpClearsNotice(t *testing.T) {
	m := newTestModel(t)
	m.notice = "no clipboard"
	require.Contains(t, m.content(), "no clipboard")
	press(m, "?")
	require.Contains(t, m.content(), "KEYS")
	press(m, "?")
	require.NotContains(t, m.content(), "no clipboard")
}

func TestModel_FooterNotices(t *testing.T) {
	m := newTestModel(t)
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"actor"}})
	checkFooter := func(notice string) {
		t.Helper()
		lines := strings.Split(m.content(), "\n")
		require.Equal(t, notice, lines[22])
		require.NotContains(t, lines[23], "…")
	}
	checkFooter("")
	press(m, "enter")
	checkFooter("")
	press(m, "/", "a")
	checkFooter(" /a▏")
	require.Contains(t, m.content(), "enter apply")
	press(m, "esc")
	m.notice = strings.Repeat("x", 75)
	checkFooter(" " + m.notice)
}

func TestModel_HelpFooter(t *testing.T) {
	for _, m := range []*Model{newTestModel(t), widePreview(t)} {
		press(m, "?")
		lines := strings.Split(m.content(), "\n")
		require.Equal(t, " ? back", lines[len(lines)-1])
	}
}

func TestModel_Layout(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 155, Height: 26})
	m.Update(tableNamesLoadedMsg{handle: "@test", names: []string{"actor", strings.Repeat("表", 80), "film"}})
	require.True(t, m.View().AltScreen)
	require.NotContains(t, m.content(), "r preview")
	press(m, "enter")
	v := m.content()
	require.Contains(t, v, "TABLES")
	require.Contains(t, v, "│")
	require.Contains(t, v, "▸ actor")
	require.Contains(t, strings.Split(v, "\n")[25], "r preview rows")
	require.NotContains(t, v, "\x1b")
	press(m, "G")
	require.Contains(t, m.content(), "▸ film")
	for _, colors := range []bool{true, false} {
		m.cfg.Pr = output.NewPrinting()
		m.cfg.Pr.EnableColor(colors)
		for _, w := range []int{1, 12, 29, 60, 80, 120} {
			for _, h := range []int{1, 3, 6, 12, 24} {
				m.Update(tea.WindowSizeMsg{Width: w, Height: h})
				lines := strings.Split(m.content(), "\n")
				require.Len(t, lines, h)
				for _, line := range lines {
					require.LessOrEqual(t, ansi.StringWidth(line), w, line)
				}
			}
		}
	}
}

func TestRun_QuitImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := Run(ctx, nil, newTestModel(t).cfg, nil, &bytes.Buffer{})
	require.ErrorIs(t, err, context.Canceled)
}
