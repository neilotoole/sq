package erdimgw_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"image/png"
	"io"
	"io/fs"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
	"github.com/xo/zuzu/text/humanist"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/erdimgw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// newTestSource builds a small deterministic two-table source
// (actor + film_actor, with film_actor.actor_id → actor.actor_id) and links
// its foreign keys so FK.Incoming is populated.
func newTestSource() *metadata.Source {
	actor := &metadata.Table{
		Name: "actor", TableType: "table", RowCount: new(int64(200)),
		Columns: []*metadata.Column{
			{Name: "actor_id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "first_name", Position: 2, ColumnType: "TEXT", Kind: kind.Text},
		},
	}
	filmActor := &metadata.Table{
		Name: "film_actor", TableType: "table", RowCount: new(int64(5462)),
		Columns: []*metadata.Column{
			{Name: "actor_id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "film_id", Position: 2, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
		},
		FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{{
			Name: "fk_film_actor_actor", Table: "film_actor", Columns: []string{"actor_id"},
			RefTable: "actor", RefColumns: []string{"actor_id"},
		}}},
	}
	src := &metadata.Source{
		Handle: "@test", Name: "testdb", Driver: drivertype.Type("sqlite3"),
		Schema: "main", Tables: []*metadata.Table{actor, filmActor},
	}
	metadata.LinkForeignKeys(nil, src)
	return src
}

// TestSVG_SourceMetadata renders the whole-source ERD to SVG and checks it's
// valid SVG markup carrying the table names.
func TestSVG_SourceMetadata(t *testing.T) {
	buf := &bytes.Buffer{}
	w := erdimgw.NewSVGMetadataWriter(buf, io.Discard, output.NewPrinting())
	require.NoError(t, w.SourceMetadata(newTestSource(), true))

	out := buf.String()
	require.Contains(t, out, "<svg", "output should be SVG markup")
	require.Contains(t, out, "actor")
	require.Contains(t, out, "film_actor")
}

// TestSVG_TableMetadata renders a focused single-table ERD to SVG.
func TestSVG_TableMetadata(t *testing.T) {
	src := newTestSource()
	filmActor := src.Table("film_actor")
	require.NotNil(t, filmActor)

	buf := &bytes.Buffer{}
	w := erdimgw.NewSVGMetadataWriter(buf, io.Discard, output.NewPrinting())
	require.NoError(t, w.TableMetadata(filmActor))

	out := buf.String()
	require.Contains(t, out, "<svg")
	require.Contains(t, out, "film_actor")
}

// TestPNG_SourceMetadata renders the whole-source ERD to PNG and checks the
// bytes decode as a non-empty PNG image. PNG raster output isn't byte-stable
// across platforms/library versions, so we validate by decoding rather than
// by golden comparison.
func TestPNG_SourceMetadata(t *testing.T) {
	buf := &bytes.Buffer{}
	w := erdimgw.NewPNGMetadataWriter(buf, io.Discard, output.NewPrinting())
	require.NoError(t, w.SourceMetadata(newTestSource(), true))

	require.True(t, strings.HasPrefix(buf.String(), "\x89PNG\r\n\x1a\n"),
		"output should start with the PNG magic bytes")

	img, err := png.Decode(bytes.NewReader(buf.Bytes()))
	require.NoError(t, err)
	require.Positive(t, img.Bounds().Dx())
	require.Positive(t, img.Bounds().Dy())
}

// TestPNG_restoresGC verifies that drawing a PNG leaves the garbage collector's
// setting as it was.
func TestPNG_restoresGC(t *testing.T) {
	orig := debug.SetGCPercent(100)
	t.Cleanup(func() { debug.SetGCPercent(orig) })

	for _, percent := range []int{-1, 10, 100, 400} {
		debug.SetGCPercent(percent)
		w := erdimgw.NewPNGMetadataWriter(io.Discard, io.Discard, output.NewPrinting())
		require.NoError(t, w.SourceMetadata(newTestSource(), true))
		require.Equal(t, percent, debug.SetGCPercent(percent))
	}
}

// openFunc is a file system that has no files. It calls itself for each attempt
// to open one.
type openFunc func()

func (f openFunc) Open(name string) (fs.File, error) {
	f()
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// TestPNG_limitsGC verifies that the garbage collector runs more often while a
// PNG is drawn. The search for a font that has a character is part of that.
func TestPNG_limitsGC(t *testing.T) {
	orig := debug.SetGCPercent(100)
	t.Cleanup(func() { debug.SetGCPercent(orig) })

	var got []int
	fonts := openFunc(func() {
		percent := debug.SetGCPercent(100)
		debug.SetGCPercent(percent)
		got = append(got, percent)
	})
	src := newTestSource()
	src.Tables[0].Name = "a\u2318" // The built-in font lacks this character.
	w := erdimgw.NewPNGMetadataWriterFonts(io.Discard, io.Discard, fonts)
	require.NoError(t, w.SourceMetadata(src, true))
	require.NotEmpty(t, got)
	require.Equal(t, 20, got[len(got)-1])
}

// TestLimitGarbage verifies that the garbage collector runs more often, unless
// the user already made it run even more often.
func TestLimitGarbage(t *testing.T) {
	orig := debug.SetGCPercent(100)
	t.Cleanup(func() { debug.SetGCPercent(orig) })

	for percent, want := range map[int]int{-1: 20, 10: 10, 100: 20, 400: 20} {
		debug.SetGCPercent(percent)
		restore := erdimgw.LimitGarbage()
		require.Equal(t, want, debug.SetGCPercent(want))
		restore()
		require.Equal(t, percent, debug.SetGCPercent(percent))
	}
}

// TestUnsupported verifies that operations with no ERD representation return
// an error and write nothing, rather than emitting an empty (invalid) image.
func TestUnsupported(t *testing.T) {
	for _, newWriter := range map[string]func(*bytes.Buffer) output.MetadataWriter{
		"png": func(b *bytes.Buffer) output.MetadataWriter {
			return erdimgw.NewPNGMetadataWriter(b, io.Discard, output.NewPrinting())
		},
		"svg": func(b *bytes.Buffer) output.MetadataWriter {
			return erdimgw.NewSVGMetadataWriter(b, io.Discard, output.NewPrinting())
		},
	} {
		buf := &bytes.Buffer{}
		w := newWriter(buf)

		// Overview mode (showSchema=false) carries no schema to diagram.
		require.Error(t, w.SourceMetadata(newTestSource(), false))
		require.Error(t, w.DBProperties(map[string]any{"k": "v"}))
		require.Error(t, w.DriverMetadata(nil))
		require.Error(t, w.Catalogs("sakila", []string{"sakila"}))
		require.Error(t, w.Schemata("public", []*metadata.Schema{{Name: "public"}}))
		require.Empty(t, buf.String())
	}
}

// TestNothingToRender verifies that a source/table with nothing to diagram
// returns an error and writes nothing, rather than producing an empty image.
func TestNothingToRender(t *testing.T) {
	buf := &bytes.Buffer{}
	w := erdimgw.NewSVGMetadataWriter(buf, io.Discard, output.NewPrinting())

	src := &metadata.Source{
		Handle: "@empty", Name: "empty", Driver: drivertype.Type("sqlite3"),
		Tables: []*metadata.Table{{Name: "t", TableType: "table"}},
	}
	require.Error(t, w.SourceMetadata(src, true))
	require.Empty(t, buf.String())

	buf.Reset()
	require.Error(t, w.TableMetadata(&metadata.Table{Name: "t", TableType: "table"}))
	require.Empty(t, buf.String())
}

// TestConcurrentRender verifies that writers can render at the same time.
func TestConcurrentRender(t *testing.T) {
	t.Parallel()

	const goroutines = 8
	var wg sync.WaitGroup
	errs := make([]error, goroutines)
	outs := make([]string, goroutines)

	for i := range goroutines {
		wg.Go(func() {
			buf := &bytes.Buffer{}
			errs[i] = erdimgw.NewSVGMetadataWriter(buf, io.Discard, output.NewPrinting()).
				SourceMetadata(newTestSource(), true)
			outs[i] = buf.String()
		})
	}
	wg.Wait()

	for i := range goroutines {
		require.NoError(t, errs[i])
		require.Contains(t, outs[i], "<svg")
		require.Contains(t, outs[i], "film_actor")
	}
}

// namedTable returns a table with the given name, and one column.
func namedTable(name string) *metadata.Table {
	return &metadata.Table{Name: name, TableType: "table", Columns: []*metadata.Column{
		{Name: "id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
	}}
}

// TestFonts verifies that a character that the built-in font lacks is drawn
// with the machine's fonts, and that there's a warning if they lack it too.
func TestFonts(t *testing.T) {
	// The built-in font lacks this character, but humanist.Font has it.
	const special = "\u2318"

	machineFonts := fstest.MapFS{"font.ttf": {Data: humanist.Font().Data()}}
	lastResort := fstest.MapFS{"fonts/LastResort.otf": {Data: humanist.Font().Data()}}
	const wantWarning = "sq: warning: the diagram is missing some characters, " +
		"because no font on this machine has them\n"

	testCases := []struct {
		name        string
		table       string
		fonts       fstest.MapFS
		wantSVG     string
		wantWarning string
	}{
		{name: "built_in", table: "\u00e9t\u00e9", fonts: nil, wantSVG: ">\u00e9t\u00e9</text>"},
		{name: "machine", table: "a" + special, fonts: machineFonts, wantSVG: special},
		{name: "missing", table: "a" + special, fonts: nil, wantSVG: ">a</text>", wantWarning: wantWarning},
		{name: "last_resort", table: "a" + special, fonts: lastResort, wantSVG: ">a</text>", wantWarning: wantWarning},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
			require.NoError(t, erdimgw.NewSVGMetadataWriterFonts(out, errOut, tc.fonts).
				TableMetadata(namedTable(tc.table)))
			require.Contains(t, out.String(), tc.wantSVG)
			require.Equal(t, tc.wantWarning, errOut.String())

			out.Reset()
			errOut.Reset()
			require.NoError(t, erdimgw.NewPNGMetadataWriterFonts(out, errOut, tc.fonts).
				TableMetadata(namedTable(tc.table)))
			_, err := png.Decode(out)
			require.NoError(t, err)
			require.Equal(t, tc.wantWarning, errOut.String())
		})
	}
}

// TestSVG_textLength verifies that each text in an SVG has a textLength, so
// that it fits its cell even if the viewer doesn't have the font.
func TestSVG_textLength(t *testing.T) {
	src := newTestSource()
	src.Tables[0].Columns[1].ColumnType = `enum('a','<b>&"c"')`

	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	require.NoError(t, erdimgw.NewSVGMetadataWriter(out, errOut, output.NewPrinting()).
		SourceMetadata(src, true))
	require.Empty(t, errOut.String())

	texts := svgTexts(t, out)
	require.Contains(t, texts, `enum('a','<b>&"c"')`)
	require.Subset(t, texts, []string{"INTEGER", "PK", ",", "FK"})
	require.Contains(t, texts, "fk_film_actor_actor")
}

// newNamedSource returns a source that uses name for a table, and for a column,
// a type and a foreign key of the table "child", which refers to it.
func newNamedSource(name string) *metadata.Source {
	child := &metadata.Table{
		Name: "child", TableType: "table",
		Columns: []*metadata.Column{{Name: name, Position: 1, ColumnType: name, Kind: kind.Int}},
		FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{{
			Name: "fk" + name, Table: "child", Columns: []string{name}, RefTable: name, RefColumns: []string{"id"},
		}}},
	}
	src := &metadata.Source{Handle: "@test", Tables: []*metadata.Table{namedTable(name), child}}
	metadata.LinkForeignKeys(nil, src)
	return src
}

// nbsp is the space between a type and a key marker. It's a no-break space, so
// that a viewer doesn't drop it.
const nbsp = "\u00a0"

// namedSourceTexts returns the texts in the diagram of newNamedSource(name).
func namedSourceTexts(name string) []string {
	return []string{name, "id", "INTEGER", nbsp, "PK", "child", name, name, nbsp, "FK", "fk" + name}
}

// TestSVG_names verifies that a diagram shows names as they are, whatever
// characters they have.
func TestSVG_names(t *testing.T) {
	for _, name := range []string{
		`a\`, `a\b`, `\N`, `"q"`, `it's`, `<b>x</b>`, `&amp;`, `&#65;`, `]]>`,
		`{a|b}`, `a:b`, `node`, `-1.5`, `//c`, `#c`, `$x^2$`,
	} {
		t.Run(name, func(t *testing.T) {
			src := newNamedSource(name)
			out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
			w := erdimgw.NewSVGMetadataWriter(out, errOut, output.NewPrinting())
			require.NoError(t, w.SourceMetadata(src, true))
			require.ElementsMatch(t, namedSourceTexts(name), svgTexts(t, out))

			// The parent is just a name here.
			out.Reset()
			require.NoError(t, w.TableMetadata(src.Table("child")))
			require.ElementsMatch(t, []string{name, "child", name, name, nbsp, "FK", "fk" + name}, svgTexts(t, out))
			require.Empty(t, errOut.String())
		})
	}
}

// TestSVG_injection verifies that names from the database can't add anything to
// an SVG but text: no scripts, links, images, styles or attributes.
func TestSVG_injection(t *testing.T) {
	allowed := []string{"svg", "g", "rect", "path", "text"}

	for _, name := range []string{
		`<script>evil()</script>`,
		`</text><script>evil()</script><text>`,
		`<text font-size="14" onload="evil()">x</text>`,
		`"><img src=x onerror=evil()>`,
		`" onmouseover="evil()`,
		`<image href="http://evil.example/x.png"/>`,
		`<img src="/evil.png"/>`,
		`<a xlink:href="javascript:evil()">x</a>`,
		`</td></tr></table>>]; evil [URL="javascript:evil()"]; x [label=<`,
		`<td href="javascript:evil()">x</td>`,
		`</style><style>@import "http://evil.example";</style>`,
		`&lt;script&gt;evil()&lt;/script&gt;`,
		`&#60;script&#62;evil()`,
		`<![CDATA[<script>evil()</script>]]>`,
		`<!DOCTYPE x [<!ENTITY evil SYSTEM "file:///etc/passwd">]>&evil;`,
		`<?xml-stylesheet href="http://evil.example"?>`,
		`--><script>evil()</script><!--`,
		`[x](javascript:evil())`,
		`$$\href{javascript:evil()}{x}$$`,
		`http://evil.example/`,
	} {
		t.Run(name, func(t *testing.T) {
			out := &bytes.Buffer{}
			w := erdimgw.NewSVGMetadataWriter(out, io.Discard, output.NewPrinting())
			require.NoError(t, w.SourceMetadata(newNamedSource(name), true))
			svg := out.Bytes()

			dec := xml.NewDecoder(bytes.NewReader(svg))
			for {
				tok, err := dec.Token()
				if errors.Is(err, io.EOF) {
					break
				}
				require.NoError(t, err)
				switch tok := tok.(type) {
				case xml.StartElement:
					require.Contains(t, allowed, tok.Name.Local)
					for _, attr := range tok.Attr {
						require.NotContains(t, attr.Value, "evil", attr.Name.Local)
						require.False(t, strings.HasPrefix(attr.Name.Local, "on"), attr.Name.Local)
					}
				case xml.EndElement, xml.CharData:
				default:
					require.Fail(t, "unexpected XML", "%T: %v", tok, tok)
				}
			}

			require.ElementsMatch(t, namedSourceTexts(name), svgTexts(t, bytes.NewReader(svg)))
		})
	}
}

// svgTexts returns the content of each text element in svg. It requires each to
// have a textLength.
func svgTexts(t *testing.T, svg io.Reader) []string {
	t.Helper()
	var texts []string
	dec := xml.NewDecoder(svg)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return texts
		}
		require.NoError(t, err)
		el, ok := tok.(xml.StartElement)
		if !ok || el.Name.Local != "text" {
			continue
		}
		var text struct {
			Length float64 `xml:"textLength,attr"`
			Adjust string  `xml:"lengthAdjust,attr"`
			Text   string  `xml:",chardata"`
		}
		require.NoError(t, dec.DecodeElement(&text, &el))
		require.Positive(t, text.Length, text.Text)
		require.Equal(t, "spacingAndGlyphs", text.Adjust)
		texts = append(texts, text.Text)
	}
}
