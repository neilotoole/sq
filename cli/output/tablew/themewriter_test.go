package tablew_test

import (
	"bytes"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
)

// TestThemeWriter_Show_from checks that the FROM column is blank for an
// element the theme sets itself, and otherwise says where the style came from.
func TestThemeWriter_Show_from(t *testing.T) {
	t.Parallel()

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)

	info := output.ThemeInfo{Name: "mine", Builtin: true, Coverage: "both"}
	elements := []output.ThemeElement{
		{Key: "header", FromTheme: "mine", FromKey: "header", Fg: "blue"},
		{Key: "label", FromTheme: "mine", FromKey: "muted", Attrs: []string{"faint"}},
		{Key: "key", FromTheme: "nord", FromKey: "key", Fg: "#81a1c1"},
		{Key: "hint", FromTheme: "nord", FromKey: "muted", Fg: "#4c566a"},
		{Key: "sql.type", FromTheme: "mine", FromKey: "sql.type"},
	}
	err := tablew.NewThemeWriter(buf, pr).Show(info, elements, output.ThemeTerminal{}, nil)
	require.NoError(t, err)
	got := buf.String()

	wantRows := []string{
		`ELEMENT\s+FROM\s+STYLE`,
		`header\s+fg:blue`,
		`label\s+via muted\s+attrs:faint`,
		`key\s+nord\s+fg:#81a1c1`,
		`hint\s+muted in nord\s+fg:#4c566a`,
		`sql.type\s+\{\}`,
	}
	for _, want := range wantRows {
		require.Regexp(t, regexp.MustCompile(`(?m)^`+want+`\s*$`), got)
	}
}
