package output_test

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/htmlw"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/markdownw"
	"github.com/neilotoole/sq/cli/output/mermaidw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// baselineLocation is a location whose output is subtracted from the output for
// each case, leaving the lines that depend on the location.
const baselineLocation = "/baseline/zzz.csv"

// TestMetadataLocation_Golden records how the writers of source metadata, and
// the JSON ping writer, show each core location of the corpus.
func TestMetadataLocation_Golden(t *testing.T) {
	loccorpus.Setup(t)

	renderers := metadataRenderers()
	baselines := make([]string, len(renderers))
	for i, r := range renderers {
		baselines[i] = r.render(t, baselineLocation)
	}

	got := map[string]string{}
	for _, c := range loccorpus.Cases() {
		if !c.Core {
			continue
		}

		var sb strings.Builder
		for i, r := range renderers {
			out := r.render(t, c.Location)
			fmt.Fprintf(&sb, "== %s\n%s", r.name, newLines(baselines[i], out))
		}
		got[c.Name] = sb.String()
	}
	golden.Check(t, "testdata/location_golden.txt", got)
}

type metadataRenderer struct {
	name   string
	render func(t *testing.T, loc string) string
}

// metadataRenderers returns a renderer for each writer, with redaction on and
// off, and for a location that's a template and one that's resolved.
func metadataRenderers() []metadataRenderer {
	// The table writer has its own code for each value of showSchema, and
	// mermaid draws only the schema.
	writers := []struct {
		name        string
		fn          func(out io.Writer, pr *output.Printing) output.MetadataWriter
		showSchemas []bool
	}{
		{"table", tablew.NewMetadataWriter, []bool{false, true}},
		{"markdown", markdownw.NewMetadataWriter, []bool{false}},
		{"html", func(out io.Writer, pr *output.Printing) output.MetadataWriter {
			return htmlw.NewMetadataWriter(out, pr, false)
		}, []bool{false}},
		{"json", jsonw.NewMetadataWriter, []bool{false}},
		{"yaml", yamlw.NewMetadataWriter, []bool{false}},
		{"mermaid", mermaidw.NewMetadataWriter, []bool{true}},
	}

	newPrinting := func(redact bool) *output.Printing {
		pr := output.NewPrinting()
		pr.EnableColor(false)
		pr.Redact = redact
		return pr
	}

	var renderers []metadataRenderer
	for _, redact := range []bool{true, false} {
		for _, resolved := range []bool{false, true} {
			suffix := fmt.Sprintf(" redact=%v resolved=%v", redact, resolved)
			newLoc := func(loc string) location.Loc {
				if resolved {
					return location.ParseLiteral(drivertype.None, loc)
				}
				return location.Parse(drivertype.None, loc)
			}
			for _, w := range writers {
				for _, showSchema := range w.showSchemas {
					renderers = append(renderers, metadataRenderer{
						name: fmt.Sprintf("%s%s schema=%v", w.name, suffix, showSchema),
						render: func(t *testing.T, loc string) string {
							t.Helper()
							buf := &bytes.Buffer{}
							md := &metadata.Source{
								Handle:   "@h",
								Location: newLoc(loc),
								// Mermaid draws nothing for a source with no columns.
								Tables: []*metadata.Table{{
									Name:    "actor",
									Columns: []*metadata.Column{{Name: "actor_id", ColumnType: "INTEGER"}},
								}},
							}
							require.NoError(t, w.fn(buf, newPrinting(redact)).SourceMetadata(md, showSchema))
							return buf.String()
						},
					})
				}
			}

			renderers = append(renderers, metadataRenderer{
				name: "ping" + suffix,
				render: func(t *testing.T, loc string) string {
					t.Helper()
					buf := &bytes.Buffer{}
					src := &source.Source{Handle: "@h", Location: newLoc(loc)}
					w := jsonw.NewPingWriter(buf, newPrinting(redact))
					require.NoError(t, w.Result(src, 1500*time.Millisecond, nil))
					return buf.String()
				},
			})
		}
	}
	return renderers
}

// newLines returns the lines of out that aren't in baseline.
func newLines(baseline, out string) string {
	counts := map[string]int{}
	for line := range strings.Lines(baseline) {
		counts[line]++
	}

	var sb strings.Builder
	for line := range strings.Lines(out) {
		if counts[line] > 0 {
			counts[line]--
			continue
		}
		sb.WriteString(line)
	}
	return sb.String()
}
