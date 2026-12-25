package stringz_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
)

// TestPrintable checks that text can't change the terminal: tabs, other
// control characters and invalid UTF-8 are shown as visible characters,
// and other text is unchanged.
func TestPrintable(t *testing.T) {
	t.Parallel()
	require.Equal(t, "Nord, cool blues. 日本", stringz.Printable("Nord, cool blues. 日本"))
	require.Equal(t, "→key: x", stringz.Printable("\tkey: x"))
	require.Equal(t, "·[31mred·[0m", stringz.Printable("\x1b[31mred\x1b[0m"))
	require.Equal(t, "a·b·c", stringz.Printable("a\x00b\xffc"))
	require.Equal(t, "https://x·]52;c;aGk=··line2", stringz.Printable("https://x\x1b]52;c;aGk=\a\nline2"))
}
