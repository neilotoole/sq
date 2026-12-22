package explore

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/colorprofile"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/record"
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
	keys                            keyMap
	cfg                             Config
	jobs                            sync.RWMutex
	width, height                   int
	focused                         paneID
	scroll, pan                     int
	filtering, help, reloading      bool
}

// The event loop owns the buffer. Replies from an earlier preview, even
// another query on the same table, carry a different buffer pointer.
type previewBuffer struct {
	err   error
	lines []string
	meta  record.Meta
	rows  []record.Record
	done  bool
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
		focusedSrc: cfg.FocusedSrc,
		focusedTbl: cfg.FocusedTable, copyFn: clipboard.WriteAll, width: 80, height: 24,
		sources: newSourcesPane(cfg.Sources, cfg.FocusedSrc, cfg.Active),
		schema:  newSchemaTree(cfg.FocusedSrc.Handle),
	}
	if cfg.OpenTables || cfg.FocusedTable != "" {
		m.focused = paneSchema
	}
	return m, nil
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	if m.fetcher == nil {
		return nil
	}
	if m.stopSource != nil {
		m.stopSource()
	}
	m.sourceCtx, m.stopSource = context.WithCancel(m.ctx)
	return tea.Batch(
		m.load(fetchSourceOverviewCmd(m.sourceCtx, m.fetcher, m.focusedSrc.Handle)),
		m.load(fetchTableNamesCmd(m.sourceCtx, m.fetcher, m.focusedSrc.Handle)),
	)
}

// load ties a result to the tree it was requested for, including across a reload.
func (m *Model) load(cmd tea.Cmd) tea.Cmd {
	tree := m.schema
	return m.job(m.sourceCtx, func() tea.Msg { return sourceReply{tree: tree, msg: cmd()} })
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
	switch v := msg.(type) {
	case sourceReply:
		if v.tree != m.schema {
			return m, nil
		}
		msg = v.msg
	case previewReply:
		if v.buf != m.preview {
			return m, nil
		}
		msg = v.msg
	}
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
	case tea.KeyPressMsg:
		return m, m.press(v)
	case sourceOverviewLoadedMsg:
		if v.handle == m.focusedSrc.Handle {
			m.overview, m.overviewErr = v.meta, v.err
		}
	case tableNamesLoadedMsg:
		if v.handle != m.focusedSrc.Handle {
			return m, nil
		}
		m.namesErr = v.err
		if m.reloading {
			m.reloading = false
			m.notice = ""
			if v.err == nil {
				m.notice = m.cfg.Pr.Success.Sprint("✓") + m.cfg.Pr.Hint.Sprint(" Reloaded tables for "+v.handle)
			}
		}
		if v.err != nil {
			return m, nil
		}
		m.schema.setTableNames(v.names)
		if m.focusedTbl != "" {
			if !m.schema.selectTable(m.focusedTbl) {
				m.notice = m.cfg.Pr.Warning.Sprint("! Table not found: " + stringz.Printable(m.focusedTbl))
				m.focusedTbl = ""
			}
		}
		if m.focused != paneSources {
			return m, m.syncTable()
		}
	case tableMetaLoadedMsg:
		if v.handle != m.focusedSrc.Handle {
			return m, nil
		}
		m.schema.setTableMeta(v.tableName, v.meta)
		if v.tableName == m.focusedTbl {
			m.tableErr = v.err
		}
	case previewMetaLoadedMsg:
		if m.preview != nil {
			m.preview.meta = v.recMeta
		}
	case previewRowsAppendedMsg:
		if m.preview != nil {
			m.preview.rows = append(m.preview.rows, v.rows...)
			m.preview.done = v.done
			m.preview.lines = nil
		}
	case previewErrMsg:
		if m.preview != nil {
			m.preview.err = v.err
			m.preview.lines = nil
		}
	}
	return m, nil
}

func (m *Model) press(msg tea.KeyPressMsg) tea.Cmd {
	m.notice = ""
	k := m.keys
	switch {
	case msg.String() == "ctrl+c":
		m.finalHandle = ""
		return tea.Quit
	case m.filtering:
		return m.editFilter(msg)
	case key.Matches(msg, k.Quit):
		m.finalHandle = m.currentAddress()
		return tea.Quit
	case key.Matches(msg, k.Help) || m.help:
		m.help = !m.help
		return nil
	case key.Matches(msg, k.Copy):
		m.copyCurrentAddress()
	case key.Matches(msg, k.Refresh):
		if m.sources.selectedSource() == nil {
			return nil
		}
		m.notice = m.cfg.Pr.Hint.Sprint("Reloading " + stringz.Printable(m.focusedSrc.Handle) + "…")
		m.reloading = true
		return m.resetSource(m.focusedSrc)
	case key.Matches(msg, k.Preview) && m.focused != paneSources:
		return m.startPreview()
	case key.Matches(msg, k.Back):
		if m.focused == paneDetail {
			return m.focus(paneSchema)
		}
		if m.filter() != "" {
			return m.applyFilter("")
		}
		if m.focused == paneSchema {
			return m.focus(paneSources)
		}
		return tea.Quit
	case key.Matches(msg, k.Filter) && m.focused != paneDetail:
		m.filtering = true
	case key.Matches(msg, k.Tab):
		return m.focus((m.focused + 1) % numPanes)
	case key.Matches(msg, k.ShiftTab):
		return m.focus((m.focused + numPanes - 1) % numPanes)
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

func (m *Model) focus(next paneID) tea.Cmd {
	if m.sources.selectedSource() == nil || next == m.focused {
		return nil
	}
	if next == paneDetail && m.schema.selectedTableName() == "" {
		return nil
	}
	m.closePreview()
	m.focused = next
	if next == paneSources {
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
	m.schema = newSchemaTree(src.Handle)
	return m.Init()
}

// syncTable requests metadata once per table, as the cursor moves. A
// response for a previous row can fill its cache without changing focus.
func (m *Model) syncTable() tea.Cmd {
	if !m.schema.loaded {
		return nil
	}
	name := m.schema.selectedTableName()
	if m.focusedTbl != name {
		m.tableErr = nil
	}
	m.focusedTbl = name
	n := m.schema.table(name)
	if n == nil || n.tableMeta != nil || n.loading || m.fetcher == nil {
		return nil
	}
	n.loading = true
	m.tableErr = nil
	return m.load(fetchTableMetaCmd(m.sourceCtx, m.fetcher, m.focusedSrc.Handle, name))
}

// Address returns an SLQ selector, quoting unusual table names.
func Address(handle, table string) string {
	if table == "" {
		return handle
	}
	if _, _, err := source.ParseTableHandle("." + table); err != nil || strings.TrimSpace(table) != table {
		table = stringz.EncodeStringLiteral(table)
	}
	return handle + "." + table
}

func (m *Model) currentAddress() string {
	if m.sources.selectedSource() == nil || m.focused != paneSources && m.schema.filter != "" && m.focusedTbl == "" {
		return ""
	}
	return Address(m.focusedSrc.Handle, m.focusedTbl)
}

func (m *Model) copyCurrentAddress() {
	addr := m.currentAddress()
	if addr == "" {
		return
	}
	pr := m.cfg.Pr
	if err := m.copyFn(addr); err != nil {
		m.notice = pr.Error.Sprint("✗ " + stringz.Printable(errz.Wrap(err, "copy to clipboard failed").Error()))
		return
	}
	m.notice = pr.Success.Sprint("✓") + pr.Hint.Sprint(" Copied ") + pr.Handle.Sprint(stringz.Printable(addr))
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
	if m.previewFn == nil || m.focusedTbl == "" {
		return nil
	}
	m.closePreview()
	m.focused = paneDetail
	ctx, stop := context.WithCancel(m.sourceCtx)
	m.stopPreview = stop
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
		tea.WithWindowSize(m.width, m.height), tea.WithColorProfile(colorprofile.TrueColor), tea.WithoutSignalHandler())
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
