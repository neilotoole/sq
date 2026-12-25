package explore

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/colorprofile"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Config specifies the initial selection and output styles. Active marks
// the configured source independently of the source under the cursor.
type Config struct {
	FocusedSrc, Active *source.Source
	Pr                 *output.Printing
	FocusedTable       string
	Sources            []*source.Source
	PreviewRows        int
	ProgressDelay      time.Duration
	Progress           bool
	OpenTables         bool
}

type paneID int

const (
	paneSources paneID = iota
	paneSchema
	paneDetail
)

const numPanes = 3

// Model shows one list (sources or tables) and the current item's details.
// The details can take focus for scrolling, or for a row preview.
type Model struct {
	sourceCtx                       context.Context
	stopSource                      context.CancelFunc
	stopTable                       context.CancelFunc
	tableSlot                       chan struct{}
	ctx                             context.Context
	fetcher                         metaFetcher
	previewFn                       previewFunc
	sendFn                          func(tea.Msg)
	copyFn                          func(string) error
	stopPreview                     context.CancelFunc
	sources                         *sourcesPane
	schema                          *schemaTree
	overview                        *metadata.Source
	preview                         *previewBuffer
	focusedSrc                      *source.Source
	overviewErr, namesErr, tableErr error
	focusedTbl                      string
	finalHandle                     string
	notice                          string
	loads                           loadProgress
	keys                            keyMap
	cfg                             Config
	jobs                            sync.RWMutex
	width, height                   int
	focused                         paneID
	scroll, pan                     int
	filtering, help                 bool
	reloading, reloaded             bool
}

// NewModel constructs the browser. A table argument opens the table list.
func NewModel(cfg Config) (*Model, error) {
	if cfg.FocusedSrc == nil {
		return nil, errz.New("explore: a source is required")
	}
	if len(cfg.Sources) == 0 {
		cfg.Sources = []*source.Source{cfg.FocusedSrc}
	}
	if cfg.Pr == nil {
		cfg.Pr = output.NewPrinting()
		cfg.Pr.EnableColor(false)
	}
	if cfg.PreviewRows <= 0 {
		cfg.PreviewRows = 100
	}
	m := &Model{
		cfg: cfg, keys: defaultKeys(),
		ctx: context.Background(), sourceCtx: context.Background(),
		tableSlot:  make(chan struct{}, 1),
		focusedSrc: cfg.FocusedSrc,
		focusedTbl: cfg.FocusedTable, copyFn: clipboard.WriteAll,
		sources: newSourcesPane(cfg.Sources, cfg.FocusedSrc, cfg.Active),
		schema:  newSchemaTree(cfg.FocusedSrc.Handle),
	}
	if cfg.OpenTables || cfg.FocusedTable != "" {
		m.focused = paneSchema
	}
	return m, nil
}

// Init waits for the first usable window size before loading the source.
func (m *Model) Init() tea.Cmd {
	return nil
}

func (m *Model) loadSource() tea.Cmd {
	if m.fetcher == nil {
		return nil
	}
	m.cancelTable()
	if m.stopSource != nil {
		m.stopSource()
	}
	m.sourceCtx, m.stopSource = context.WithCancel(m.ctx)
	m.loads.source = time.Now()
	ctx, f, handle := m.sourceCtx, m.fetcher, m.focusedSrc.Handle
	load := tea.Batch(
		m.load(ctx, fetchSourceOverviewCmd(ctx, f, handle)),
		m.load(ctx, fetchTableNamesCmd(ctx, f, handle)),
	)
	if !m.reloading {
		return load
	}

	// Wait off the event loop for canceled queries to release their grips.
	// A preview may still be sending its final message to the event loop.
	return func() tea.Msg {
		m.jobs.Lock()
		defer m.jobs.Unlock()
		if ctx.Err() != nil {
			return nil
		}
		if err := f.Reset(); err != nil {
			return sourceReply{ctx: ctx, msg: tableNamesLoadedMsg{handle: handle, err: err}}
		}
		return load()
	}
}

// load ties a result to the request that started it, even on a return
// visit to the same table.
func (m *Model) load(ctx context.Context, cmd tea.Cmd) tea.Cmd {
	return m.job(ctx, func() tea.Msg { return sourceReply{ctx: ctx, msg: cmd()} })
}

// Bubble Tea may start an already queued command after the program exits.
// Only touch the database while the program still owns its run resources.
func (m *Model) job(ctx context.Context, cmd tea.Cmd) tea.Cmd {
	return func() tea.Msg {
		m.jobs.RLock()
		defer m.jobs.RUnlock()
		if ctx.Err() != nil {
			return nil
		}
		return cmd()
	}
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if tick, ok := msg.(progressTick); ok {
		if tick != m.loads.tick {
			return m, nil
		}
		m.loads.tick = nil
		return m, m.withProgress(nil)
	}
	m.loads.layout = nil
	return m, m.withProgress(m.update(msg))
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	switch v := msg.(type) {
	case sourceReply:
		if v.ctx.Err() != nil {
			return nil
		}
		msg = v.msg
	case previewReply:
		if v.buf != m.preview {
			return nil
		}
		msg = v.msg
	}
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		if !m.tooSmall() && m.stopSource == nil {
			return m.loadSource()
		}
	case tea.KeyPressMsg:
		return m.press(v)
	case tea.PasteMsg:
		if p := m.preview; !m.tooSmall() && p != nil && p.mode == previewFind {
			p.setQuery(m.cfg.Pr, p.query+v.Content)
		}
	case sourceOverviewLoadedMsg:
		if v.handle == m.focusedSrc.Handle {
			m.overview, m.overviewErr = v.meta, v.err
		}
	case tableNamesLoadedMsg:
		if v.handle != m.focusedSrc.Handle {
			return nil
		}
		m.namesErr = v.err
		if m.reloading {
			m.reloading = false
			m.reloaded = v.err == nil
			m.notice = ""
		}
		if v.err != nil {
			return nil
		}
		m.schema.setTableNames(v.names)
		if m.schema.restoreGroup != "" && m.focused != paneSources {
			// The old heading disappeared. Let the user choose another row.
			m.focused = paneSchema
			m.reloaded = false
		}
		if m.focusedTbl != "" {
			if !m.schema.selectTable(m.focusedTbl) {
				m.notice = m.cfg.Pr.Warning.Sprint("! Table not found: " + stringz.Printable(m.focusedTbl))
				m.focusedTbl = ""
			}
		}
		if m.focused != paneSources {
			return m.syncTable()
		}
	case tableMetaLoadedMsg:
		if v.handle != m.focusedSrc.Handle {
			return nil
		}
		if tr := m.schema; tr.checkingFK() && tr.pending.table.tableName == v.tableName {
			target := tr.pending
			tr.pending = nil
			m.cancelTable()
			if v.err != nil {
				m.notice = m.cfg.Pr.Error.Sprint("! " + stringz.Printable(v.err.Error()))
				return nil
			}
			return m.visitForeignKey(target, v.meta)
		}
		m.schema.setTableMeta(v.tableName, v.meta)
		if v.tableName == m.focusedTbl {
			m.cancelTable()
			m.tableErr = v.err
			m.finishFollow()
		}
	case previewMetaLoadedMsg:
		if m.preview != nil {
			m.preview.meta = v.recMeta
		}
	case previewRowsAppendedMsg:
		if m.preview != nil {
			m.preview.appendRows(m.cfg.Pr, v, m.cfg.PreviewRows)
		}
	case previewErrMsg:
		if p := m.preview; p != nil {
			p.err = v.err
			p.inspecting = false
			// Keep capturing search text, but never copy from a failed query.
			if p.mode == previewCopy {
				p.mode = previewTable
			}
		}
	}
	return nil
}

func (m *Model) press(msg tea.KeyPressMsg) tea.Cmd {
	k := m.keys
	if msg.String() == "ctrl+c" {
		m.finalHandle = ""
		return tea.Quit
	}
	if m.tooSmall() {
		// The resize prompt takes precedence over filter and search input.
		if key.Matches(msg, k.Quit) {
			return m.acceptSelection()
		}
		return nil
	}
	m.notice = ""
	m.reloaded = false
	if m.preview != nil {
		m.preview.waiting = false
	}
	switch {
	case m.filtering:
		return m.editFilter(msg)
	case m.preview != nil && m.preview.mode == previewFind:
		m.preview.editFind(m.cfg.Pr, msg)
		return nil
	case key.Matches(msg, k.Quit):
		return m.acceptSelection()
	case m.preview != nil && m.preview.mode == previewCopy:
		m.copyPreview(msg)
		return nil
	case key.Matches(msg, k.Help) || m.help:
		m.help = !m.help
		return nil
	case key.Matches(msg, k.Copy):
		m.copyCurrentAddress()
		return nil
	case m.focused != paneSources && m.preview == nil && key.Matches(msg, k.FK):
		m.showForeignKeys()
		return nil
	}
	if m.schema.pending != nil && m.interruptFollow(msg) {
		return nil
	}
	switch {
	case key.Matches(msg, k.Refresh):
		if m.sources.selectedSource() == nil {
			return nil
		}
		m.reloading = true
		return m.resetSource(m.focusedSrc)
	case key.Matches(msg, k.Preview) && m.focused != paneSources:
		return m.startPreview()
	case key.Matches(msg, k.Back):
		if m.preview != nil && m.preview.back() {
			return nil
		}
		if m.focused == paneDetail {
			return m.focus(paneSchema)
		}
		if m.filter() != "" {
			return m.applyFilter("")
		}
		if m.focused == paneSchema {
			if m.schema.collapseGroup() {
				return m.syncTable()
			}
			return m.focus(paneSources)
		}
		return tea.Quit
	case key.Matches(msg, k.Filter) && m.focused != paneDetail:
		m.filtering = true
	case key.Matches(msg, k.Tab):
		return m.focus((m.focused + 1) % numPanes)
	case key.Matches(msg, k.ShiftTab):
		return m.focus((m.focused + numPanes - 1) % numPanes)
	case m.preview != nil:
		m.pressPreview(msg)
	case m.focused != paneSources && key.Matches(msg, k.JumpBack):
		m.jumpBack()
	case m.focused != paneSources && key.Matches(msg, k.Enter) && m.schema.onForeignKey():
		return m.followForeignKey()
	case m.focused == paneDetail:
		return m.scrollDetail(msg)
	case key.Matches(msg, k.Right):
		return m.focus(m.focused + 1)
	case key.Matches(msg, k.Left):
		return m.focus(paneSources)
	case m.focused == paneSources:
		if key.Matches(msg, k.Enter, k.Space) {
			return m.focus(paneSchema)
		}
		m.sources.update(msg, k)
		return m.syncSource()
	case m.focused == paneSchema:
		if key.Matches(msg, k.Enter) && !m.schema.selectedNode().expandable() {
			return m.focus(paneDetail)
		}
		m.schema.update(msg, k)
		return m.syncTable()
	}
	return nil
}

func (m *Model) acceptSelection() tea.Cmd {
	m.finalHandle = m.currentAddress()
	return tea.Quit
}

func (m *Model) focus(next paneID) tea.Cmd {
	if m.sources.selectedSource() == nil || next == m.focused {
		return nil
	}
	if next == paneDetail && m.schema.selectedNode() == nil {
		return nil
	}
	m.closePreview()
	m.focused = next
	if next == paneSources {
		m.cancelTable()
		m.focusedTbl = ""
		m.tableErr = nil
		return nil
	}
	return m.syncTable()
}

func (m *Model) filter() string {
	if m.focused == paneSources {
		return m.sources.filter
	}
	return m.schema.filter
}

func (m *Model) editFilter(msg tea.KeyPressMsg) tea.Cmd {
	f := m.filter()
	switch msg.Code {
	case tea.KeyEnter:
		m.filtering = false
		return nil
	case tea.KeyEscape:
		m.filtering = false
		return m.applyFilter("")
	case tea.KeyBackspace:
		_, n := utf8.DecodeLastRuneInString(f)
		f = f[:len(f)-n]
	default:
		if msg.Text == "" {
			return nil
		}
		f += msg.Text
	}
	return m.applyFilter(f)
}

func (m *Model) applyFilter(f string) tea.Cmd {
	if m.focused == paneSources {
		m.sources.setFilter(f)
		return m.syncSource()
	}
	m.schema.setFilter(f)
	return m.syncTable()
}

func (m *Model) syncSource() tea.Cmd {
	if src := m.sources.selectedSource(); src != nil && src.Handle != m.focusedSrc.Handle {
		return m.resetSource(src)
	}
	return nil
}

func (m *Model) resetSource(src *source.Source) tea.Cmd {
	m.closePreview()
	if src.Handle != m.focusedSrc.Handle {
		m.focusedTbl = ""
		m.reloading = false
	}
	m.focusedSrc = src
	m.overview, m.overviewErr, m.namesErr, m.tableErr = nil, nil, nil, nil
	schema := newSchemaTree(src.Handle)
	if m.reloading && m.focused != paneSources {
		schema.restoreGroup = m.schema.groupLabel()
	}
	m.schema = schema
	return m.loadSource()
}

func (m *Model) cancelTable() {
	if m.stopTable != nil {
		m.stopTable()
		m.stopTable = nil
	}
}

// syncTable fetches uncached metadata only for the current selection.
func (m *Model) syncTable() tea.Cmd {
	if !m.schema.loaded {
		return nil
	}
	n := m.schema.selectedTable()
	if n == nil {
		m.cancelTable()
		m.focusedTbl = ""
		m.tableErr = nil
		return nil
	}
	name := n.tableName
	if m.focusedTbl != name {
		m.cancelTable()
		m.tableErr = nil
	}
	m.focusedTbl = name
	// Back can restore an expanded branch whose load was still pending
	// at the time of the jump. Populate it when the user visits it again.
	if n.expanded && n.children == nil && n.tableMeta != nil {
		m.schema.setTableMeta(name, n.tableMeta)
	}
	if n.tableMeta != nil || m.stopTable != nil || m.fetcher == nil {
		return nil
	}
	m.tableErr = nil
	return m.loadTable(name)
}

func (m *Model) loadTable(name string) tea.Cmd {
	ctx, stop := context.WithCancel(m.sourceCtx)
	m.stopTable = stop
	m.loads.table = time.Now()
	load := m.load(ctx, fetchTableMetaCmd(ctx, m.fetcher, m.focusedSrc.Handle, name))
	// Some drivers finish a count even after cancellation. Bound active
	// queries and let superseded requests leave the queue immediately.
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case m.tableSlot <- struct{}{}:
			defer func() { <-m.tableSlot }()
			return load()
		}
	}
}

func (m *Model) currentAddress() string {
	if m.sources.selectedSource() == nil {
		return ""
	}
	// An empty table name has no SLQ address. Don't substitute the source
	// for it, a heading or a missing selection.
	if m.focused != paneSources && m.focusedTbl == "" &&
		(m.schema.filter != "" || m.schema.selectedNode() != nil || m.schema.restoreGroup != "") {
		return ""
	}
	return Address(m.focusedSrc.Handle, m.focusedTbl)
}

func (m *Model) copyCurrentAddress() {
	addr := m.currentAddress()
	if addr == "" {
		return
	}
	m.copyText(addr, m.cfg.Pr.Handle.Sprint(stringz.Printable(addr)))
}

func (m *Model) copyText(text, description string) {
	pr := m.cfg.Pr
	if err := m.copyFn(text); err != nil {
		m.notice = pr.Error.Sprint("✗ " + stringz.Printable(errz.Wrap(err, "copy to clipboard failed").Error()))
		return
	}
	m.notice = pr.Success.Sprint("✓") + pr.Hint.Sprint(" Copied ") + description
}

func (m *Model) closePreview() {
	if m.stopPreview != nil {
		m.stopPreview()
		m.stopPreview = nil
	}
	m.preview = nil
	m.scroll, m.pan = 0, 0
}

func (m *Model) startPreview() tea.Cmd {
	if m.previewFn == nil || !m.schema.loaded || m.focusedTbl == "" {
		return nil
	}
	m.closePreview()
	m.focused = paneDetail
	ctx, stop := context.WithCancel(m.sourceCtx)
	m.stopPreview = stop
	m.loads.rows = time.Now()
	buf := &previewBuffer{}
	m.preview = buf
	handle, table, n := m.focusedSrc.Handle, m.focusedTbl, m.cfg.PreviewRows
	send, fetch := m.sendFn, m.previewFn
	return m.job(ctx, func() tea.Msg {
		defer stop()
		fetch(ctx, func(msg any) { send(previewReply{buf: buf, msg: msg}) }, handle, table, n)
		return nil
	})
}

// Run runs the browser until the user quits. A cancellation returns no address.
func Run(ctx context.Context, ru *run.Run, cfg Config, in io.Reader, out io.Writer) (string, error) {
	m, err := NewModel(cfg)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		// Bubble Tea does not wait for commands in flight.
		cancel()
		m.jobs.Lock()
		m.closePreview()
		m.jobs.Unlock()
	}()
	m.ctx = ctx
	if ru != nil {
		rf := newRunFetcher(ru)
		m.fetcher, m.previewFn = rf, rf.runPreview
	}
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out),
		tea.WithWindowSize(80, 24), tea.WithColorProfile(colorprofile.TrueColor), tea.WithoutSignalHandler())
	m.sendFn = p.Send
	_, err = p.Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return "", errz.Err(ctx.Err())
	}
	if err != nil {
		return "", errz.Wrap(err, "explore")
	}
	return m.finalHandle, nil
}
