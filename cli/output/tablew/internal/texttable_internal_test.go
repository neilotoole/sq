package internal

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTable_headerStyleSkipsPadding checks that the header style covers each
// header's text, not the padding around it: an underlined header would
// otherwise be underlined across the gap between columns.
func TestTable_headerStyleSkipsPadding(t *testing.T) {
	headers := []string{"a", "bb", "c"}
	for _, align := range []int{AlignLeft, AlignRight, AlignCenter} {
		plain := renderHeader(t, align, nil, headers)
		styled := renderHeader(t, align, func(a ...any) string {
			return "<" + a[0].(string) + ">"
		}, headers)

		// Each header is wrapped on its own, with no padding inside.
		for _, h := range headers {
			require.Contains(t, styled, "<"+h+">")
		}
		require.NotRegexp(t, `<[^>]* [^>]*>`, styled)
		// Removing the style gives the unstyled header.
		require.Equal(t, plain, strings.NewReplacer("<", "", ">", "").Replace(styled))
	}
}

func renderHeader(t *testing.T, align int, trans textTransFunc, headers []string) string {
	t.Helper()
	buf := &bytes.Buffer{}
	tbl := NewTable(buf)
	tbl.SetAutoFormatHeaders(false)
	tbl.SetBorder(false)
	tbl.SetCenterSeparator("")
	tbl.SetColumnSeparator("")
	tbl.SetRowSeparator("")
	tbl.SetBorders(Border{})
	tbl.SetHeaderAlignment(align)
	if trans != nil {
		tbl.SetHeaderTrans(trans)
	}
	tbl.SetHeader(headers)
	tbl.Append([]string{"12345678", "1", "1"})
	require.NoError(t, tbl.RenderAll(t.Context()))
	line, _, _ := strings.Cut(buf.String(), "\n")
	return line
}
