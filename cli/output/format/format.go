package format

import (
	"github.com/neilotoole/sq/libsq/core/errz"
)

// Format is an output format such as json or xml.
type Format string

// UnmarshalText implements encoding.TextUnmarshaler.
func (f *Format) UnmarshalText(text []byte) error {
	switch Format(text) {
	default:
		return errz.Errorf("unknown output format {%s}", string(text))
	case JSON, JSONA, JSONL, Text, Raw,
		HTML, Markdown, MermaidERD, PNGERD, SVGERD, XLSX, XML,
		CSV, TSV, YAML, Vertical:
	case "table":
		// Legacy: the "text" format used to be named "table".
		text = []byte(Text)
	}

	*f = Format(text)
	return nil
}

// String returns the format value.
func (f Format) String() string {
	return string(f)
}

// Output format values.
const (
	Text     Format = "text"
	JSON     Format = "json"
	JSONL    Format = "jsonl"
	JSONA    Format = "jsona"
	HTML     Format = "html"
	Markdown Format = "markdown"
	// MermaidERD emits a bare Mermaid.js erDiagram. It's implemented only for
	// sq inspect (source and table schema diagrams), so it's deliberately
	// absent from All: query commands have no record writer for it.
	MermaidERD Format = "mermaid-erd"
	// PNGERD renders sq inspect's schema entity-relationship diagram to a PNG
	// image. Like MermaidERD it's inspect-only (source and table schema) with
	// no record writer, so it's deliberately absent from All.
	PNGERD Format = "png-erd"
	// SVGERD renders sq inspect's schema entity-relationship diagram to an SVG
	// image. Inspect-only with no record writer; see PNGERD.
	SVGERD Format = "svg-erd"
	XLSX   Format = "xlsx"
	XML    Format = "xml"
	CSV    Format = "csv"
	TSV    Format = "tsv"
	Raw    Format = "raw"
	YAML   Format = "yaml"
	// Vertical prints one column per line, which is easier to read than Text if
	// there are many columns. It's only for records: other output falls back to
	// Text.
	Vertical Format = "vertical"
)

// All returns a new slice containing all format.Format values.
//
// All deliberately omits MermaidERD: it's an inspect-only metadata format with
// no record writer, so advertising it for query commands (shell completion,
// format parity) would be misleading. See MermaidERD's doc comment.
func All() []Format {
	return []Format{
		Text,
		Vertical,
		JSON,
		JSONL,
		JSONA,
		Raw,
		HTML,
		Markdown,
		XLSX,
		XML,
		CSV,
		TSV,
		YAML,
	}
}
