package progress

import (
	"fmt"
	"time"

	runewidth "github.com/mattn/go-runewidth"
	mpb "github.com/vbauerster/mpb/v8"
	"github.com/vbauerster/mpb/v8/decor"

	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/runtimez"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

const (
	msgMaxLen = 36
	barWidth  = 28
	boxWidth  = 64
)

type alignment struct {
	msg     decor.WC
	counter decor.WC
	percent decor.WC
	timer   decor.WC
	mem     decor.WC
}

func newAlignment() *alignment {
	return &alignment{
		msg:     decor.WC{C: decor.DSyncWidth},
		counter: decor.WC{C: decor.DSyncWidth},
		percent: decor.WC{C: decor.DSyncWidth},
		timer:   decor.WC{C: decor.DSyncWidth},
		mem:     decor.WC{C: decor.DSyncWidth},
	}
}

// DefaultColors returns the default colors used for the progress bars. They
// match sq's built-in default theme on a dark background; the CLI replaces
// them with the user's theme.
func DefaultColors() *Colors {
	style := func(fg uint8, attrs colorz.Attr) *colorz.Style {
		spec := colorz.Spec{Attrs: attrs}
		if fg != noFg {
			spec.Fg = colorz.Color{Kind: colorz.ColorANSI, N: fg}
		}
		return colorz.NewStyle(spec)
	}
	const red, green, yellow, cyan = 1, 2, 3, 6
	return &Colors{
		Error:    style(red, colorz.AttrBold),
		Filler:   style(green, colorz.AttrBold|colorz.AttrFaint),
		MemUsage: style(green, colorz.AttrFaint),
		Message:  style(noFg, colorz.AttrFaint),
		Percent:  style(cyan, colorz.AttrFaint),
		Size:     style(noFg, colorz.AttrFaint),
		Waiting:  style(yellow, colorz.AttrFaint),
		Timer:    style(yellow, colorz.AttrFaint),
		Warning:  style(yellow, 0),
	}
}

// noFg means no foreground color, for DefaultColors.
const noFg = 255

// Colors is the set of colors used for the progress bars.
type Colors struct {
	Error    *colorz.Style
	Filler   *colorz.Style
	MemUsage *colorz.Style
	Message  *colorz.Style
	Percent  *colorz.Style
	Size     *colorz.Style
	Timer    *colorz.Style
	Waiting  *colorz.Style
	Warning  *colorz.Style

	// disabled is controlled by EnableColor.
	disabled bool
}

func (c *Colors) styles() []**colorz.Style {
	return []**colorz.Style{
		&c.Error, &c.Filler, &c.MemUsage, &c.Message, &c.Percent,
		&c.Size, &c.Timer, &c.Waiting, &c.Warning,
	}
}

// Clone returns a deep copy of c, or nil if c is nil.
func (c *Colors) Clone() *Colors {
	if c == nil {
		return nil
	}
	c2 := &Colors{disabled: c.disabled}
	src, dst := c.styles(), c2.styles()
	for i := range src {
		*dst[i] = (*src[i]).Clone()
	}
	return c2
}

// IsEnabled returns true if color is enabled for c. A nil c is not enabled.
func (c *Colors) IsEnabled() bool {
	return c != nil && !c.disabled
}

// EnableColor enables or disables color for the progress bars.
func (c *Colors) EnableColor(enable bool) {
	if c == nil {
		return
	}

	c.disabled = !enable
	for _, s := range c.styles() {
		if enable {
			(*s).EnableColor()
		} else {
			(*s).DisableColor()
		}
	}
}

func colorize(decorator decor.Decorator, c *colorz.Style) decor.Decorator {
	return decor.Meta(decorator, func(s string) string {
		return c.Sprint(s)
	})
}

var spinnerFrames = []string{"∙∙∙", "●∙∙", "●∙∙", "∙●∙", "∙●∙", "∙∙●", "∙∙●", "∙∙∙"}

// SpinnerFrame returns the unstyled frame at elapsed time for callers
// that own the terminal and draw their own progress indicators.
func SpinnerFrame(elapsed time.Duration) string {
	i := int64(max(0, elapsed) / RedrawInterval)
	return spinnerFrames[i%int64(len(spinnerFrames))]
}

func spinnerStyle(c *colorz.Style) mpb.SpinnerStyleComposer {
	style := mpb.SpinnerStyle(spinnerFrames...)
	if c != nil {
		style = style.Meta(func(s string) string {
			return c.Sprint(s)
		})
	}
	return style
}

func barStyle(c *colorz.Style) mpb.BarStyleComposer {
	clr := func(s string) string {
		return c.Sprint(s)
	}

	frames := []string{"∙", "●", "●", "●", "∙"}
	return mpb.BarStyle().
		Lbound("  ").Rbound("  ").
		Filler("∙").FillerMeta(clr).
		Padding(" ").
		Tip(frames...).TipMeta(clr)
}

// OptTimer is an BarOpt that causes the bar to display elapsed seconds.
var OptTimer = optTimer{}

var _ BarOpt = optTimer{}

// wsprefix is the spacing prefix for widgets.

type optTimer struct{}

func (optTimer) apply(p *Progress, cfg *barConfig) {
	startTime := time.Now()
	fn := func(s decor.Statistics) string {
		var msg string
		if !s.Completed {
			msg = "   " + time.Since(startTime).Round(time.Second).String()
		}
		return msg
	}
	cfg.timerWidget = colorize(decor.Any(fn, p.align.timer), p.colors.Timer)
}

// OptMemUsage is an BarOpt that causes the bar to display program
// memory usage.
var OptMemUsage = optMemUsage{}

var _ BarOpt = optMemUsage{}

type optMemUsage struct{}

func (optMemUsage) apply(p *Progress, cfg *barConfig) {
	fn := func(_ decor.Statistics) string {
		stats := runtimez.MemStats()
		return "  " + fmt.Sprintf("(% .1f)", decor.SizeB1000(stats.Sys)) //nolint:gosec
	}
	cfg.memoryWidget = colorize(decor.Any(fn, p.align.mem), p.colors.MemUsage)
}

func nopWidget(p *Progress, wc decor.WC) decor.Decorator {
	return colorize(decor.Name("", wc), p.colors.Size) // Shouldn't matter which color we use
}

// msgWidth returns msg shortened or padded to exactly msgMaxLen terminal
// columns. It measures with runewidth, as mpb does to align the bars.
func msgWidth(msg string) string {
	return runewidth.FillRight(stringz.Ellipsify(msg, msgMaxLen), msgMaxLen)
}

func staticMsgWidget(p *Progress, msg string) decor.Decorator {
	return colorize(decor.Name(msgWidth(msg), p.align.msg), p.colors.Message)
}
