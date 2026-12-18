package cli_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/testsrc"
)

func TestCmdDriverLs_Text(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		header []string
		row    string
	}{
		{
			name:   "default",
			header: []string{"DRIVER", "DESCRIPTION"},
			row:    `(?m)^rss +RSS \(Really Simple Syndication\) *$`,
		},
		{
			name:   "verbose",
			args:   []string{"-v"},
			header: []string{"DRIVER", "DESCRIPTION", "USER-DEFINED", "DOC"},
			row:    `(?m)^rss +RSS \(Really Simple Syndication\) +true +https://en\.wikipedia\.org/wiki/RSS#Example *$`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := testrun.New(context.Background(), t, nil)
			tr.Run.Config.Ext.UserDrivers = testh.DriverDefsFrom(t, testsrc.PathDriverDefRSS)
			require.NoError(t, tr.Exec(append([]string{"driver", "ls", "--monochrome"}, tc.args...)...))

			out := tr.Out.String()
			header, _, _ := strings.Cut(out, "\n")
			require.Equal(t, tc.header, strings.Fields(header))
			require.Regexp(t, tc.row, out)
		})
	}
}
