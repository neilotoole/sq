package mermaidw

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
)

// colorPrinting returns a color-enabled *output.Printing for the colorizer
// unit tests, scoped to mermaid. EnableColor(true) sets each style's enabled flag,
// so the wrapped output contains
// ANSI escapes even under NO_COLOR, TERM=dumb, or a non-TTY test sink.
func colorPrinting() *output.Printing {
	pr := output.NewPrinting()
	pr.EnableColor(true)
	return pr.Scoped(theme.ScopeMermaid)
}

// TestColorize_passthrough confirms colorize returns its input unchanged when
// there's no color config (nil) or in monochrome mode — the two states in
// which non-TTY output must stay byte-identical to the plain diagram.
func TestColorize_passthrough(t *testing.T) {
	const src = "erDiagram\n    actor {\n        int id PK\n    }\n"

	require.Equal(t, src, colorize(src, nil), "nil Printing")

	mono := output.NewPrinting()
	mono.EnableColor(false)
	require.Equal(t, src, colorize(src, mono), "monochrome Printing")
}

// TestColorizeLine covers each line-grammar branch directly, including the
// parity branches mirrored from #691 that sq's own renderer never emits
// (comments, label-less relationships) and the safe passthrough for an
// unrecognized line.
func TestColorizeLine(t *testing.T) {
	pr := colorPrinting()

	testCases := map[string]struct {
		in   string
		want string
	}{
		"blank": {
			in:   "",
			want: "",
		},
		"indent_only": {
			in:   "    ",
			want: "    ",
		},
		"keyword": {
			in:   "erDiagram",
			want: pr.Keyword.Sprint("erDiagram"),
		},
		"entity_open": {
			in:   "    actor {",
			want: "    " + pr.Name.Sprint("actor") + " " + pr.PuncBrace.Sprint("{"),
		},
		"entity_open_quoted": {
			in:   `    "weird table" {`,
			want: "    " + pr.Name.Sprint(`"weird table"`) + " " + pr.PuncBrace.Sprint("{"),
		},
		// A quoted entity name can contain an ER-cardinality substring (e.g.
		// "o--"); relationship detection must not mistake this entity-open line
		// for a relationship and leave it uncolored.
		"entity_open_quoted_cardinality_substring": {
			in:   `    "weird o--table" {`,
			want: "    " + pr.Name.Sprint(`"weird o--table"`) + " " + pr.PuncBrace.Sprint("{"),
		},
		"entity_close": {
			in:   "    }",
			want: "    " + pr.PuncBrace.Sprint("}"),
		},
		"attr_no_keys": {
			in:   "        text first_name",
			want: "        " + pr.Type.Sprint("text") + " first_name",
		},
		"attr_keys": {
			in:   "        int actor_id PK,FK",
			want: "        " + pr.Type.Sprint("int") + " actor_id" + pr.Tag.Sprint(" PK,FK"),
		},
		"relationship_label": {
			in: `    actor ||--o{ film_actor : "fk"`,
			want: "    " + pr.Name.Sprint("actor") + " " + pr.Punc.Sprint("||--o{") +
				" " + pr.Name.Sprint("film_actor") + " : " + pr.String.Sprint(`"fk"`),
		},
		// sq always emits a label, but #691's grammar (and this colorizer)
		// handles the label-less form too.
		"relationship_no_label": {
			in: "    actor ||--o{ film_actor",
			want: "    " + pr.Name.Sprint("actor") + " " + pr.Punc.Sprint("||--o{") +
				" " + pr.Name.Sprint("film_actor"),
		},
		// sq never emits comments, but the grammar colors them faint.
		"comment": {
			in:   "    %% a note",
			want: "    " + pr.Comment.Sprint("%% a note"),
		},
		// A line matching no token shape is emitted unchanged rather than
		// corrupted.
		"unrecognized_passthrough": {
			in:   "    one two three four five",
			want: "    one two three four five",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, colorizeLine(tc.in, pr))
		})
	}
}
