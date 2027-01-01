// Package erdimgw implements output.MetadataWriter for the "png-erd" and
// "svg-erd" formats: sq inspect's schema entity-relationship diagram
// rendered to a PNG or SVG image file. The diagram is generated as Graphviz
// DOT (see cli/output/internal/erddot) and drawn by zuzu, which is pure Go, so
// image export needs no external tool, browser, or network.
//
// Like mermaidw, it supports only source and table schema inspection
// (SourceMetadata and TableMetadata); the other metadata operations have no
// ERD representation and return errUnsupported.
package erdimgw

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"runtime/debug"
	"slices"

	"github.com/xo/zuzu"
	"github.com/xo/zuzu/text"
	"github.com/xo/zuzu/text/system"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/internal/erddot"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// pngScale is the number of pixels in a PNG per unit of the diagram. A text of
// size 14 is then as large as 14pt at 96 DPI.
const pngScale = 96.0 / 72

var _ output.MetadataWriter = (*metadataWriter)(nil)

// errUnsupported is returned by the metadata operations that have no ERD
// representation.
var errUnsupported = errz.New(
	"the png-erd and svg-erd formats support only source and table schema diagrams",
)

// errNothingToRender is returned when there's no diagram to draw, i.e. no
// tables with columns and no foreign keys. As with mermaidw, the diagram is
// the entire output, so an empty render is an error rather than an empty
// (and invalid) image file.
var errNothingToRender = errz.New(
	"the png-erd/svg-erd format has nothing to render: no columns or foreign keys found",
)

// drawFunc draws chart, and returns the bytes of the image. The report lists
// what couldn't be drawn.
type drawFunc func(ctx context.Context, chart *zuzu.Chart, opts ...zuzu.RenderOption) ([]byte, zuzu.Report, error)

// metadataWriter implements output.MetadataWriter for the "png-erd" and
// "svg-erd" formats, rendering the schema ERD to an image via zuzu.
type metadataWriter struct {
	out    io.Writer
	errOut io.Writer
	draw   drawFunc

	// fonts holds the machine's fonts. They're used only for a diagram with
	// characters that zuzu's built-in font lacks, so that any other diagram
	// looks the same on every machine.
	fonts fs.FS
}

// NewPNGMetadataWriter returns an output.MetadataWriter that renders the
// schema ERD to a PNG image. Warnings are written to errOut. The
// *output.Printing arg is accepted for call-site consistency with the other
// metadata writers but is unused: the image has its own fixed colors, and no
// redaction or provenance.
func NewPNGMetadataWriter(out, errOut io.Writer, _ *output.Printing) output.MetadataWriter {
	return &metadataWriter{out: out, errOut: errOut, draw: drawPNG, fonts: system.Fonts()}
}

// NewSVGMetadataWriter returns an output.MetadataWriter that renders the
// schema ERD to an SVG image. See NewPNGMetadataWriter regarding the other
// args.
func NewSVGMetadataWriter(out, errOut io.Writer, _ *output.Printing) output.MetadataWriter {
	return &metadataWriter{out: out, errOut: errOut, draw: drawSVG, fonts: system.Fonts()}
}

// SourceMetadata implements output.MetadataWriter. It renders the
// whole-source ERD. Overview mode (showSchema=false) carries no table
// schema, so there's nothing to diagram and it returns errUnsupported.
func (w *metadataWriter) SourceMetadata(md *metadata.Source, showSchema bool) error {
	if !showSchema {
		return errUnsupported
	}

	// Render with a stable table ordering (tables before views, then by
	// name), matching the mermaidw/markdownw/htmlw ERDs.
	tables := append([]*metadata.Table(nil), md.Tables...)
	slices.SortFunc(tables, compareTables)

	return w.render(erddot.SourceDiagram(tables))
}

// TableMetadata implements output.MetadataWriter, rendering a focused
// single-table ERD.
func (w *metadataWriter) TableMetadata(md *metadata.Table) error {
	return w.render(erddot.TableDiagram(md, nil))
}

// render draws the DOT source and writes the image to w.out. It returns
// errNothingToRender when dot is empty (erddot returns "" when there's nothing
// to draw).
func (w *metadataWriter) render(dot string) error {
	if dot == "" {
		return errNothingToRender
	}

	ctx := context.Background()
	chart, parseReport, err := zuzu.Parse([]byte(dot), zuzu.WithDialect(zuzu.DOT))
	if err != nil {
		return errz.Wrap(err, "render ERD: parse DOT")
	}

	var opts []zuzu.RenderOption
	if len(text.NewEstimate().Missing(dot)) > 0 {
		opts = append(opts, zuzu.WithFonts(realFonts{w.fonts}))
	}

	img, drawReport, err := w.draw(ctx, chart, opts...)
	if err != nil {
		return errz.Wrap(err, "render ERD")
	}

	if _, err = w.out.Write(img); err != nil {
		return errz.Err(err)
	}

	w.warn(slices.Concat(parseReport, drawReport))
	return nil
}

// warn writes a warning to w.errOut for what report says is missing from the
// diagram.
func (w *metadataWriter) warn(report zuzu.Report) {
	var missingChars bool
	for _, issue := range report {
		if errors.Is(issue, zuzu.ErrNoGlyph) {
			// There's an issue for each character: one warning will do.
			missingChars = true
			continue
		}
		_, _ = fmt.Fprintf(w.errOut, "sq: warning: the diagram may be incomplete: %s\n", issue)
	}
	if missingChars {
		_, _ = fmt.Fprintln(w.errOut, "sq: warning: the diagram is missing some characters, "+
			"because no font on this machine has them")
	}
}

// limitGarbage makes the garbage collector run more often, until restore is
// called. It affects the whole process, so calls must not overlap. It overrides
// the user's GOGC, even if that's "off", unless it's lower.
//
// The pixels of a big PNG can take hundreds of megabytes, and they're in use
// until the file is written. By default, the garbage collector lets the heap grow
// to twice what's in use before it runs, so about as much garbage again piles up.
// With this, the peak for a schema of 200 tables is 1.0GB instead of 1.7GB, and
// drawing takes slightly longer.
func limitGarbage() (restore func()) {
	const percent = 20
	prev := debug.SetGCPercent(percent)
	if prev >= 0 && prev < percent {
		// The user has set GOGC even lower.
		debug.SetGCPercent(prev)
	}
	return func() { debug.SetGCPercent(prev) }
}

// drawPNG is a drawFunc that returns a PNG.
func drawPNG(ctx context.Context, chart *zuzu.Chart, opts ...zuzu.RenderOption) ([]byte, zuzu.Report, error) {
	restoreGC := limitGarbage()
	defer restoreGC()

	img, report, err := chart.Image(ctx, append(opts, zuzu.WithScale(pngScale))...)
	if err != nil {
		return nil, nil, errz.Err(err)
	}
	buf := &bytes.Buffer{}
	if err = png.Encode(buf, img); err != nil {
		return nil, nil, errz.Err(err)
	}
	return buf.Bytes(), report, nil
}

// drawSVG is a drawFunc that returns an SVG.
func drawSVG(ctx context.Context, chart *zuzu.Chart, opts ...zuzu.RenderOption) ([]byte, zuzu.Report, error) {
	buf := &bytes.Buffer{}
	report, err := chart.SVG(ctx, buf, opts...)
	if err != nil {
		return nil, nil, errz.Err(err)
	}
	return fitSVGText(buf.Bytes()), report, nil
}

// DBProperties implements output.MetadataWriter. DB properties have no ERD
// representation.
func (w *metadataWriter) DBProperties(map[string]any) error {
	return errUnsupported
}

// DriverMetadata implements output.MetadataWriter. The driver list has no
// ERD representation.
func (w *metadataWriter) DriverMetadata([]driver.Metadata) error {
	return errUnsupported
}

// Catalogs implements output.MetadataWriter. A catalog list has no ERD
// representation.
func (w *metadataWriter) Catalogs(string, []string) error {
	return errUnsupported
}

// Schemata implements output.MetadataWriter. A schema list has no ERD
// representation.
func (w *metadataWriter) Schemata(string, []*metadata.Schema) error {
	return errUnsupported
}

// compareTables orders tables before views, then by name, so the emitted
// diagram is deterministic.
func compareTables(a, b *metadata.Table) int {
	if a.TableType == b.TableType {
		return cmp.Compare(a.Name, b.Name)
	}
	return cmp.Compare(a.TableType, b.TableType)
}
