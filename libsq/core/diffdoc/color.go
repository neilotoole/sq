package diffdoc

import (
	"github.com/neilotoole/sq/libsq/core/colorz"
)

// Colors encapsulates diff color printing config.
type Colors struct {
	// CmdTitle is the color for the diff command text. That is, the text of the
	// command that effectively triggered this diff. For example:
	//
	//  diff -U3 -r ./a/hiawatha.txt ./b/hiawatha.txt
	//
	// The command text is typically only displayed when multiple diffs are
	// printed back-to-back.
	CmdTitle *colorz.Style

	// Header is the color for diff header elements.
	//
	//  --- @diff/sakila_a.actor
	//  +++ @diff/sakila_b.actor
	//
	// A header should appear at the top of each diff.
	Header *colorz.Style

	// Section is the color for diff hunk section range elements.
	//
	//  @@ -8,9 +8,9 @@
	//
	// The above is a section.
	Section *colorz.Style

	// SectionComment is the color for (optional) diff hunk section comments.
	//
	//  @@ -8,9 +8,9 @@ Here's some context.
	//
	// The text after the second @@ is a section comment.
	SectionComment *colorz.Style

	// Insertion is the color for diff insertion "+" elements.
	Insertion *colorz.Style

	// Deletion is the color for diff deletion "-" elements.
	Deletion *colorz.Style

	// Context is the color for context lines, i.e. the lines above and below
	// the insertions and deletions.
	Context *colorz.Style

	// monochrome is controlled by EnableColor.
	monochrome bool

	// ShowHeader indicates that a header (e.g. a header row) should
	// be printed where applicable.
	//
	// REVISIT: Colors.ShowHeader may not be needed.
	ShowHeader bool
}

// NewColors returns a Colors instance. Coloring is enabled by default. The
// colors match sq's built-in default theme on a dark background; the CLI
// replaces them with the user's theme.
func NewColors() *Colors {
	fg := func(n uint8, attrs colorz.Attr) *colorz.Style {
		return colorz.NewStyle(colorz.Spec{Fg: colorz.Color{Kind: colorz.ColorANSI, N: n}, Attrs: attrs})
	}
	c := &Colors{
		ShowHeader:     true,
		monochrome:     false,
		CmdTitle:       fg(12, 0), // bright-blue
		Header:         colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrBold}),
		Deletion:       fg(1, 0), // red
		Context:        colorz.NewStyle(colorz.Spec{Attrs: colorz.AttrFaint}),
		Insertion:      fg(2, 0),                // green
		Section:        fg(13, colorz.AttrBold), // bright-magenta
		SectionComment: fg(12, 0),               // bright-blue
	}

	c.EnableColor(true)
	return c
}

// Clone returns a clone of c, or nil if c is nil.
func (c *Colors) Clone() *Colors {
	if c == nil {
		return nil
	}

	c2 := &Colors{
		monochrome: c.monochrome,
		ShowHeader: c.ShowHeader,
	}

	c2.CmdTitle = c.CmdTitle.Clone()
	c2.Header = c.Header.Clone()
	c2.Section = c.Section.Clone()
	c2.SectionComment = c.SectionComment.Clone()
	c2.Deletion = c.Deletion.Clone()
	c2.Insertion = c.Insertion.Clone()
	c2.Context = c.Context.Clone()

	return c2
}

func (c *Colors) colors() []*colorz.Style {
	return []*colorz.Style{
		c.CmdTitle,
		c.Header,
		c.Section,
		c.SectionComment,
		c.Deletion,
		c.Insertion,
		c.Context,
	}
}

// IsMonochrome returns true if in monochrome (no color) mode.
// Default is false (color enabled) for a new instance.
func (c *Colors) IsMonochrome() bool {
	return c.monochrome
}

// EnableColor enables or disables all colors.
func (c *Colors) EnableColor(enable bool) {
	if enable {
		c.monochrome = false

		for _, clr := range c.colors() {
			clr.EnableColor()
		}
		return
	}

	c.monochrome = true
	for _, clr := range c.colors() {
		clr.DisableColor()
	}
}

func (c *Colors) codes() *codes {
	return &codes{
		command:        colorz.ExtractSeqs(c.CmdTitle),
		header:         colorz.ExtractSeqs(c.Header),
		section:        colorz.ExtractSeqs(c.Section),
		sectionComment: colorz.ExtractSeqs(c.SectionComment),
		insertion:      colorz.ExtractSeqs(c.Insertion),
		deletion:       colorz.ExtractSeqs(c.Deletion),
		context:        colorz.ExtractSeqs(c.Context),
	}
}

type codes struct {
	command        colorz.Seqs
	header         colorz.Seqs
	section        colorz.Seqs
	sectionComment colorz.Seqs
	insertion      colorz.Seqs
	deletion       colorz.Seqs
	context        colorz.Seqs
}
