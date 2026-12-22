package colorz_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

func TestHyperlink(t *testing.T) {
	require.Equal(t, "\x1b]8;;https://sq.io\x1b\\sq.io\x1b]8;;\x1b\\",
		colorz.Hyperlink("https://sq.io", "sq.io"))
}
