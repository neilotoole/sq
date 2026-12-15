package oracle

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTrimColumnDefault(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		expr string
		want string
	}{
		{"empty", "", ""},
		{"trailing_padding", "7 \n\t ", "7"},
		{"line_comment", "7 -- seven\n    ", "7 -- seven\n"},
		{"line_comment_crlf", "7 -- seven \r\n\n  ", "7 -- seven\r\n"},
		{"carriage_return_in_comment", "7 -- seven\r continued\n ", "7 -- seven\r continued\n"},
		{"line_comment_at_eof", "7 -- seven", "7 -- seven\n"},
		{"line_comment_inside_expression", "(7 -- seven\n + 1)\n  ", "(7 -- seven\n + 1)"},
		{"quoted", "'it''s -- literal  '  ", "'it''s -- literal  '"},
		{"quoted_identifier", `"a""--b"."NEXTVAL" `, `"a""--b"."NEXTVAL"`},
		{"block_comment", "8 /* -- eight */  ", "8 /* -- eight */"},
		{"block_then_line_comment", "8 /* -- eight */ -- last\n  ", "8 /* -- eight */ -- last\n"},
		{"multiline_literal", "'first\n-- second'\n  ", "'first\n-- second'"},
		{"alternate_quote", "q'[that's -- literal]'  ", "q'[that's -- literal]'"},
		{"national_alternate_quote", "nQ'§that's -- literal§'  ", "nQ'§that's -- literal§'"},
		{"alternate_quote_then_comment", "q'!that's -- literal!' -- last\n  ", "q'!that's -- literal!' -- last\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tc.want, trimColumnDefault(tc.expr))
		})
	}
}
