package cli_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

func TestCmdSrcEmpty(t *testing.T) {
	for _, tc := range []struct{ format, want string }{{"--text", ""}, {"--json", "null"}, {"--yaml", "null"}} {
		tr := testrun.New(t.Context(), t, nil).Hush()
		require.NoError(t, tr.Exec("src", tc.format, "-M"))
		require.Equal(t, tc.want, strings.TrimSpace(tr.Out.String()))
	}
}

func TestCmdSrc(t *testing.T) {
	ctx := context.Background()
	th := testh.New(t)

	tr := testrun.New(ctx, t, nil).Add()
	err := tr.Exec("src")
	require.NoError(t, err)

	tr.Reset().Add(*th.Source(sakila.CSVActor))
	err = tr.Exec("src")
	require.NoError(t, err)

	err = tr.Reset().Exec(".data | .[0:5]")
	require.NoError(t, err)
	t.Log(tr.Out.String())
}
