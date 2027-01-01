package output

import (
	"log/slog"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/libsq/source/location"
)

// Printing describes color and pretty-printing options.
type Printing struct {
	// Scrubber masks secrets in error text. It's nil-safe.
	Scrubber *secret.Scrubber

	// GeneratedAt is the time the output was generated (UTC). When non-zero,
	// inspect's Markdown/HTML schema documents include a provenance line
	// ("`sq inspect` @ `<timestamp>`"). A zero value omits it (e.g. in unit
	// tests, so golden output stays deterministic).
	GeneratedAt time.Time

	// FormatDatetime formats a timestamp e.g. 2020-11-12T13:14:15Z.
	// Defaults to timez.DefaultDatetime.
	FormatDatetime func(time time.Time) string

	// FormatTime formats a time of day, e.g. 13:14:15.
	// Defaults to timez.DefaultTime.
	FormatTime func(time time.Time) string

	// FormatDate formats a date, e.g. 2020-11-12.
	// Defaults to timez.DefaultDate.
	FormatDate func(time time.Time) string

	// palette is the resolved theme the styles are built from.
	palette *theme.Palette

	// Diff contains the styles for diff output (the diff element group).
	Diff *diffdoc.Colors

	// Progress contains the styles for progress bars (the progress element
	// group). Its enabled state is independent of the other styles: progress
	// bars are written to stderr.
	Progress *progress.Colors

	// The style fields below are built from the theme (see SetTheme), for the
	// printing's scope (see Scoped). Each is named after its element; for
	// example, PuncColon is the punc.colon element. A writer uses the styles
	// of the scope it was created for.

	// Header is the style for headers, such as table column headers.
	Header *colorz.Style

	// Key is the style for keys, such as a JSON field name.
	Key *colorz.Style

	// String is the style for string values (the text kind).
	String *colorz.Style

	// StringUUID is the style for values of the uuid kind.
	StringUUID *colorz.Style

	// Number is the style for numbers.
	Number *colorz.Style

	// NumberInt is the style for values of the int kind.
	NumberInt *colorz.Style

	// NumberFloat is the style for values of the float kind.
	NumberFloat *colorz.Style

	// NumberDecimal is the style for values of the decimal kind.
	NumberDecimal *colorz.Style

	// Bool is the style for boolean values.
	Bool *colorz.Style

	// Null is the style for null values.
	Null *colorz.Style

	// Datetime is the style for datetime values.
	Datetime *colorz.Style

	// DatetimeDate is the style for values of the date kind.
	DatetimeDate *colorz.Style

	// DatetimeTime is the style for values of the time kind.
	DatetimeTime *colorz.Style

	// Duration is the style for time duration values.
	Duration *colorz.Style

	// Bytes is the style for byte (binary) values.
	Bytes *colorz.Style

	// Unknown is the style for values that can't be classified.
	Unknown *colorz.Style

	// Punc is the style for punctuation.
	Punc *colorz.Style

	// PuncQuote is the style for quote characters.
	PuncQuote *colorz.Style

	// PuncBrace is the style for braces: {}.
	PuncBrace *colorz.Style

	// PuncBracket is the style for brackets: [].
	PuncBracket *colorz.Style

	// PuncParen is the style for parentheses.
	PuncParen *colorz.Style

	// PuncColon is the style for colons.
	PuncColon *colorz.Style

	// PuncComma is the style for commas.
	PuncComma *colorz.Style

	// PuncSemicolon is the style for semicolons.
	PuncSemicolon *colorz.Style

	// PuncDot is the style for dots.
	PuncDot *colorz.Style

	// PuncOperator is the style for operators in code.
	PuncOperator *colorz.Style

	// PuncDeclaration is the style for the XML declaration.
	PuncDeclaration *colorz.Style

	// Handle is the style for source handles such as "@sakila".
	Handle *colorz.Style

	// Active is the style for the active source, group, catalog or schema.
	Active *colorz.Style

	// Location is the style for source locations.
	Location *colorz.Style

	// Name is the style for object names: tables, columns, options, keyring
	// paths.
	Name *colorz.Style

	// Tag is the style for markers such as "active" or "pk".
	Tag *colorz.Style

	// Muted is the style for secondary text.
	Muted *colorz.Style

	// Label is the style for labels such as "Version:".
	Label *colorz.Style

	// Hint is the style for hints and annotations, such as default values.
	Hint *colorz.Style

	// Error is the style for errors.
	Error *colorz.Style

	// ErrorHilite is the style for the offending span of input in a syntax
	// error report.
	ErrorHilite *colorz.Style

	// Warning is the style for warnings.
	Warning *colorz.Style

	// Success is the style for success messages.
	Success *colorz.Style

	// UpdateAvailable is the style for a newer sq release notice.
	UpdateAvailable *colorz.Style

	// Enabled is the style for "enabled" status.
	Enabled *colorz.Style

	// Disabled is the style for "disabled" status.
	Disabled *colorz.Style

	// Keyword is the style for keywords in code.
	Keyword *colorz.Style

	// Comment is the style for comments in code.
	Comment *colorz.Style

	// Type is the style for type names in code.
	Type *colorz.Style

	// Anchor is the style for YAML anchors.
	Anchor *colorz.Style

	// Alias is the style for YAML aliases.
	Alias *colorz.Style

	// Attr is the style for XML attributes.
	Attr *colorz.Style

	// StackFrame is the style for stack trace frames.
	StackFrame *colorz.Style

	// StackError is the style for errors in a stack trace.
	StackError *colorz.Style

	// StackErrorType is the style for error types in a stack trace.
	StackErrorType *colorz.Style

	// Normal applies no styling. It's not themeable.
	Normal *colorz.Style

	// NewBufferFn returns a new [ioz.Buffer] instance; it should be preferred
	// over [bytes.Buffer] when dealing large/unbounded data.
	NewBufferFn func() ioz.Buffer

	// Indent is the indent string to use when pretty-printing,
	// typically two spaces.
	Indent string

	// ExcelDatetimeFormat is the format string for datetime values.
	// See excelw.OptDatetimeFormat.
	ExcelDatetimeFormat string

	// ExcelDateFormat is the format string for date values.
	// See excelw.OptDateFormat.
	ExcelDateFormat string

	// ExcelTimeFormat is the format string for time values.
	// See excelw.OptTimeFormat.
	ExcelTimeFormat string

	// scope is the scope the styles are resolved for. See Scoped.
	scope theme.Scope

	// FlushThreshold is the size in bytes after which an output writer
	// should flush any internal buffer.
	FlushThreshold int

	// monochrome is controlled by EnableColor.
	monochrome bool

	// StripANSI indicates that the destination removes ANSI sequences
	// even when they come from the input data.
	StripANSI bool

	// ShowHeader indicates that a header (e.g. a header row) should
	// be printed where applicable.
	ShowHeader bool

	// Verbose indicates that verbose output should be printed where
	// applicable.
	Verbose bool

	// Compact indicates that output should not be pretty-printed.
	// Typically this means indentation, new lines, etc., but
	// varies by output format.
	Compact bool

	// Redact indicates that sensitive fields (such as passwords)
	// should be redacted (hidden/masked).
	Redact bool

	// FormatDatetimeAsNumber indicates that datetime values should be
	// rendered as naked numbers (instead of as a string) if possible.
	// See cli.OptDatetimeFormatAsNumber.
	FormatDatetimeAsNumber bool

	// FormatTimeAsNumber indicates that time values should be
	// rendered as naked numbers (instead of as a string) if possible.
	// See cli.OptTimeFormatAsNumber.
	FormatTimeAsNumber bool

	// FormatTimeText indicates that FormatTime also applies to a time value
	// that the driver returns as text. See TimeValue.
	FormatTimeText bool

	// FormatDateAsNumber indicates that date values should be
	// rendered as naked numbers (instead of as a string) if possible.
	// See cli.OptDateFormatAsNumber.
	FormatDateAsNumber bool

	// DecimalAsNumber renders decimal values as bare numbers rather than
	// quoted strings, in formats that distinguish the two (JSON, YAML).
	// See cli.OptFormatDecimal and issue #846.
	DecimalAsNumber bool
}

// NewPrinting returns a Printing instance. Color and pretty-print
// are enabled. The default indent is two spaces. The styles are the built-in
// default theme resolved for a dark background; use SetTheme to change them.
func NewPrinting() *Printing {
	pr := &Printing{
		NewBufferFn:            ioz.NewDefaultBuffer,
		ShowHeader:             true,
		Verbose:                false,
		Compact:                false,
		Redact:                 true,
		FlushThreshold:         1000,
		FormatDatetime:         timez.FormatFunc(timez.DefaultDatetime),
		FormatDatetimeAsNumber: false,
		FormatTime:             timez.FormatFunc(timez.DefaultTime),
		FormatTimeAsNumber:     false,
		FormatDate:             timez.FormatFunc(timez.DefaultDate),
		FormatDateAsNumber:     false,
		DecimalAsNumber:        false,
		monochrome:             false,
		Indent:                 "  ",
		Diff:                   diffdoc.NewColors(),
		Progress:               progress.DefaultColors(),
	}

	pr.applyPalette(theme.DefaultPalette())
	pr.EnableColor(true)
	return pr
}

// styleField is a style field of Printing and the element key it's built
// from.
type styleField struct {
	ptr **colorz.Style
	key theme.ElementKey
}

// styleFields returns the style fields of pr, with their keys for pr's
// scope. The diff and progress groups are handled separately.
func (pr *Printing) styleFields() []styleField {
	sc := pr.scope
	el := func(ptr **colorz.Style, element, variant string) styleField {
		return styleField{ptr: ptr, key: theme.ElementKey{Scope: sc, Element: element, Variant: variant}}
	}
	grp := func(ptr **colorz.Style, g theme.Group, element string) styleField {
		return styleField{ptr: ptr, key: theme.ElementKey{Group: g, Element: element}}
	}

	return []styleField{
		el(&pr.Header, theme.Header, ""),
		el(&pr.Key, theme.Key, ""),
		el(&pr.String, theme.String, ""),
		el(&pr.StringUUID, theme.String, theme.VariantUUID),
		el(&pr.Number, theme.Number, ""),
		el(&pr.NumberInt, theme.Number, theme.VariantInt),
		el(&pr.NumberFloat, theme.Number, theme.VariantFloat),
		el(&pr.NumberDecimal, theme.Number, theme.VariantDecimal),
		el(&pr.Bool, theme.Bool, ""),
		el(&pr.Null, theme.Null, ""),
		el(&pr.Datetime, theme.Datetime, ""),
		el(&pr.DatetimeDate, theme.Datetime, theme.VariantDate),
		el(&pr.DatetimeTime, theme.Datetime, theme.VariantTime),
		el(&pr.Duration, theme.Duration, ""),
		el(&pr.Bytes, theme.Bytes, ""),
		el(&pr.Unknown, theme.Unknown, ""),
		el(&pr.Punc, theme.Punc, ""),
		el(&pr.PuncQuote, theme.Punc, theme.VariantQuote),
		el(&pr.PuncBrace, theme.Punc, theme.VariantBrace),
		el(&pr.PuncBracket, theme.Punc, theme.VariantBracket),
		el(&pr.PuncParen, theme.Punc, theme.VariantParen),
		el(&pr.PuncColon, theme.Punc, theme.VariantColon),
		el(&pr.PuncComma, theme.Punc, theme.VariantComma),
		el(&pr.PuncSemicolon, theme.Punc, theme.VariantSemicolon),
		el(&pr.PuncDot, theme.Punc, theme.VariantDot),
		el(&pr.PuncOperator, theme.Punc, theme.VariantOperator),
		el(&pr.PuncDeclaration, theme.Punc, theme.VariantDeclaration),
		el(&pr.Handle, theme.Handle, ""),
		el(&pr.Active, theme.Active, ""),
		el(&pr.Location, theme.Location, ""),
		el(&pr.Name, theme.Name, ""),
		el(&pr.Tag, theme.Tag, ""),
		el(&pr.Muted, theme.Muted, ""),
		el(&pr.Label, theme.Label, ""),
		el(&pr.Hint, theme.Hint, ""),
		el(&pr.Error, theme.Error, ""),
		el(&pr.ErrorHilite, theme.ErrorHilite, ""),
		el(&pr.Warning, theme.Warning, ""),
		el(&pr.Success, theme.Success, ""),
		el(&pr.UpdateAvailable, theme.UpdateAvailable, ""),
		el(&pr.Enabled, theme.Enabled, ""),
		el(&pr.Disabled, theme.Disabled, ""),
		el(&pr.Keyword, theme.Keyword, ""),
		el(&pr.Comment, theme.Comment, ""),
		el(&pr.Type, theme.Type, ""),
		el(&pr.Anchor, theme.Anchor, ""),
		el(&pr.Alias, theme.Alias, ""),
		el(&pr.Attr, theme.Attr, ""),
		grp(&pr.StackFrame, theme.GroupStack, "frame"),
		grp(&pr.StackError, theme.GroupStack, "error"),
		grp(&pr.StackErrorType, theme.GroupStack, "error-type"),
	}
}

// applyPalette rebuilds every style from p, for pr's scope. Each style is
// created enabled; callers restore the enabled state.
func (pr *Printing) applyPalette(p *theme.Palette) {
	pr.palette = p
	for _, f := range pr.styleFields() {
		*f.ptr = p.Style(f.key)
	}
	pr.Normal = colorz.Plain()

	diffStyle := func(el string) *colorz.Style {
		return p.Style(theme.ElementKey{Group: theme.GroupDiff, Element: el})
	}
	if pr.Diff == nil {
		pr.Diff = diffdoc.NewColors()
	}
	diffMono := pr.Diff.IsMonochrome()
	pr.Diff.CmdTitle = diffStyle("command")
	pr.Diff.Header = diffStyle("header")
	pr.Diff.Section = diffStyle("hunk")
	pr.Diff.SectionComment = diffStyle("hunk-comment")
	pr.Diff.Insertion = diffStyle("insertion")
	pr.Diff.Deletion = diffStyle("deletion")
	pr.Diff.Context = diffStyle("context")
	pr.Diff.EnableColor(!diffMono)

	progStyle := func(el string) *colorz.Style {
		return p.Style(theme.ElementKey{Group: theme.GroupProgress, Element: el})
	}
	if pr.Progress == nil {
		pr.Progress = progress.DefaultColors()
	}
	progEnabled := pr.Progress.IsEnabled()
	pr.Progress.Filler = progStyle("bar")
	pr.Progress.Percent = progStyle("percent")
	pr.Progress.Size = progStyle("size")
	pr.Progress.MemUsage = progStyle("memory")
	pr.Progress.Message = progStyle("message")
	pr.Progress.Timer = progStyle("timer")
	pr.Progress.Waiting = progStyle("waiting")
	pr.Progress.Warning = progStyle("warning")
	pr.Progress.Error = progStyle("error")
	pr.Progress.EnableColor(progEnabled)
}

// SetTheme rebuilds every style from p, the resolved theme, keeping each
// part's color-enabled state: applying a theme never turns color on for
// output that has it off. The diff and progress styles keep their own
// enabled state.
func (pr *Printing) SetTheme(p *theme.Palette) {
	if p == nil {
		p = theme.DefaultPalette()
	}
	pr.applyPalette(p)
	pr.enableStyles(!pr.monochrome)
}

// LocText returns the function that writes a source location for output:
// location.Loc.Display, which masks secrets, if pr.Redact is true, and otherwise
// location.Loc.Reveal. Redact is false in a zero Printing. The lint rule that
// limits which files may read a location's raw text doesn't see calls of the
// returned function, so use it only for output that the user asked for.
func (pr *Printing) LocText() func(location.Loc) string {
	if pr.Redact {
		return location.Loc.Display
	}
	return location.Loc.Reveal
}

// Theme returns the resolved theme pr's styles are built from.
func (pr *Printing) Theme() *theme.Palette {
	return pr.palette
}

// Scope returns the scope pr's styles are resolved for.
func (pr *Printing) Scope() theme.Scope {
	return pr.scope
}

// Scoped returns a clone of pr with its styles resolved for scope sc, for
// example theme.ScopeJSON for a JSON writer. Each output writer uses the
// styles of its own scope, so a theme can, for example, style JSON keys
// differently from YAML keys. If pr is already scoped to sc, it's returned
// as is.
func (pr *Printing) Scoped(sc theme.Scope) *Printing {
	if pr == nil || pr.scope == sc {
		return pr
	}
	pr2 := pr.Clone()
	pr2.scope = sc
	pr2.applyPalette(pr.palette)
	pr2.enableStyles(!pr2.monochrome)
	return pr2
}

// ForKind returns the style for data values of kind k: for example,
// NumberDecimal for kind.Decimal, and Unknown for kind.Unknown.
func (pr *Printing) ForKind(k kind.Kind) *colorz.Style {
	switch k {
	case kind.Unknown:
		return pr.Unknown
	case kind.Text:
		return pr.String
	case kind.UUID:
		return pr.StringUUID
	case kind.Int:
		return pr.NumberInt
	case kind.Float:
		return pr.NumberFloat
	case kind.Decimal:
		return pr.NumberDecimal
	case kind.Bool:
		return pr.Bool
	case kind.Null:
		return pr.Null
	case kind.Datetime:
		return pr.Datetime
	case kind.Date:
		return pr.DatetimeDate
	case kind.Time:
		return pr.DatetimeTime
	case kind.Bytes:
		return pr.Bytes
	default:
		return pr.Unknown
	}
}

// ForValue returns the style for data value v, by its Go type: for example,
// NumberInt for int64 and Duration for time.Duration. Writers use it for
// values in columns of unknown kind; a value of a type it doesn't recognize
// gets Unknown, and nil gets Null.
func (pr *Printing) ForValue(v any) *colorz.Style {
	switch v.(type) {
	case nil:
		return pr.Null
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return pr.NumberInt
	case float32, float64:
		return pr.NumberFloat
	case decimal.Decimal:
		return pr.NumberDecimal
	case bool:
		return pr.Bool
	case string:
		return pr.String
	case []byte:
		return pr.Bytes
	case time.Time:
		return pr.Datetime
	case time.Duration:
		return pr.Duration
	default:
		return pr.Unknown
	}
}

// Clone returns a clone of pr, or nil if pr is nil.
func (pr *Printing) Clone() *Printing {
	if pr == nil {
		return nil
	}

	pr2 := &Printing{
		Scrubber:               pr.Scrubber,
		NewBufferFn:            pr.NewBufferFn,
		monochrome:             pr.monochrome,
		StripANSI:              pr.StripANSI,
		FlushThreshold:         pr.FlushThreshold,
		ShowHeader:             pr.ShowHeader,
		Verbose:                pr.Verbose,
		Compact:                pr.Compact,
		Indent:                 pr.Indent,
		Redact:                 pr.Redact,
		FormatDatetime:         pr.FormatDatetime,
		FormatDatetimeAsNumber: pr.FormatDatetimeAsNumber,
		FormatTime:             pr.FormatTime,
		FormatTimeAsNumber:     pr.FormatTimeAsNumber,
		FormatTimeText:         pr.FormatTimeText,
		FormatDate:             pr.FormatDate,
		FormatDateAsNumber:     pr.FormatDateAsNumber,
		DecimalAsNumber:        pr.DecimalAsNumber,
		ExcelDatetimeFormat:    pr.ExcelDatetimeFormat,
		ExcelDateFormat:        pr.ExcelDateFormat,
		ExcelTimeFormat:        pr.ExcelTimeFormat,
		GeneratedAt:            pr.GeneratedAt,
		Diff:                   pr.Diff.Clone(),
		Progress:               pr.Progress.Clone(),
		palette:                pr.palette,
		scope:                  pr.scope,
		Normal:                 pr.Normal.Clone(),
	}

	src, dst := pr.styleFields(), pr2.styleFields()
	for i := range src {
		*dst[i].ptr = (*src[i].ptr).Clone()
	}

	return pr2
}

// TimeValue returns the value that a record writer should print for val, from a
// column of kind knd. Some drivers, such as SQLite, MySQL and Postgres, return
// the values of a kind.Time column as text. If FormatTimeText is true, such a
// value is returned as a [time.Time], so that the writer formats it. Any other
// val is returned unchanged, as is text that isn't a time of day, such as
// MySQL's "100:00:00".
func (pr *Printing) TimeValue(knd kind.Kind, val any) any {
	if !pr.FormatTimeText || knd != kind.Time {
		return val
	}
	if s, ok := val.(string); ok {
		if t, ok := timez.ParseTimeOfDay(s); ok {
			return t
		}
	}
	return val
}

// ErrText returns err's message, scrubbed, or "" if err is nil.
func (pr *Printing) ErrText(err error) string {
	if err == nil {
		return ""
	}
	return pr.Scrubber.Scrub(err.Error())
}

// HumanErrText returns errz.HumanMessage(err), scrubbed.
func (pr *Printing) HumanErrText(err error) string {
	return pr.Scrubber.Scrub(errz.HumanMessage(err))
}

// LogValue implements slog.LogValuer.
func (pr *Printing) LogValue() slog.Value {
	if pr == nil {
		return slog.Value{}
	}

	attrs := []slog.Attr{
		slog.Bool("verbose", pr.Verbose),
		slog.Bool("header", pr.ShowHeader),
		slog.Bool("monochrome", pr.monochrome),
		slog.Bool("compact", pr.Compact),
		slog.Bool("redact", pr.Redact),
		slog.Int("flush-threshold", pr.FlushThreshold),
		slog.String("indent", pr.Indent),
		slog.Bool("format.datetime.number", pr.FormatDatetimeAsNumber),
		slog.Bool("format.date.number", pr.FormatDateAsNumber),
		slog.Bool("format.time.number", pr.FormatTimeAsNumber),
	}
	if pr.palette != nil {
		attrs = append(attrs, slog.String("theme", pr.palette.Name()))
	}
	return slog.GroupValue(attrs...)
}

// IsMonochrome returns true if in monochrome (no color) mode.
// Default is false (color enabled) for a new instance.
func (pr *Printing) IsMonochrome() bool {
	return pr.monochrome
}

// EnableColor enables or disables all colors, including the diff styles.
// The progress styles are not affected: they have their own enabled state.
func (pr *Printing) EnableColor(enable bool) {
	pr.Diff.EnableColor(enable)
	pr.enableStyles(enable)
}

// enableStyles enables or disables pr's own styles (not diff or progress).
func (pr *Printing) enableStyles(enable bool) {
	pr.monochrome = !enable
	for _, f := range pr.styleFields() {
		if enable {
			(*f.ptr).EnableColor()
		} else {
			(*f.ptr).DisableColor()
		}
	}
	if enable {
		pr.Normal.EnableColor()
	} else {
		pr.Normal.DisableColor()
	}
}
