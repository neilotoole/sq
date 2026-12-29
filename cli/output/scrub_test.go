package output_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/csvw"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source"
)

func TestErrorText_Scrubbed(t *testing.T) {
	const password = "hunter2pass"

	err := errz.Wrap(errz.WithHuman(errors.New("bad hunter2pass"), "human hunter2pass"),
		"open hunter2pass")

	newPrinting := func() *output.Printing {
		pr := output.NewPrinting()
		pr.EnableColor(false)
		pr.Scrubber = &secret.Scrubber{}
		pr.Scrubber.Add(password)
		return pr
	}

	requireScrubbed := func(t *testing.T, got string) {
		t.Helper()
		require.Contains(t, got, "xxxxx")
		require.NotContains(t, got, password)
	}

	t.Run("clone", func(t *testing.T) {
		pr := newPrinting()
		require.Same(t, pr.Scrubber, pr.Clone().Scrubber)
		require.Same(t, pr.Scrubber, pr.Scoped(theme.ScopeJSON).Scrubber)
	})

	t.Run("nil_error", func(t *testing.T) {
		pr := newPrinting()
		require.Empty(t, pr.ErrText(nil))
		require.Empty(t, pr.HumanErrText(nil))
	})

	for name, stacktrace := range map[string]bool{"tablew": false, "tablew_stack": true} {
		t.Run(name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			tablew.NewErrorWriter(buf, newPrinting(), stacktrace, false).Error(err, err)
			requireScrubbed(t, buf.String())
		})
	}

	for name, verbose := range map[string]bool{"jsonw": false, "jsonw_verbose": true} {
		t.Run(name, func(t *testing.T) {
			pr := newPrinting()
			pr.Verbose = verbose
			buf := &bytes.Buffer{}
			jsonw.NewErrorWriter(lg.Discard(), buf, pr).Error(err, err)
			requireScrubbed(t, buf.String())
			if verbose {
				require.Contains(t, buf.String(), "base_error")
				require.Contains(t, buf.String(), `"msg"`)
			}
		})
	}

	pingWriters := map[string]func(*bytes.Buffer, *output.Printing) output.PingWriter{
		"tablew_ping": func(buf *bytes.Buffer, pr *output.Printing) output.PingWriter {
			return tablew.NewPingWriter(buf, pr)
		},
		"jsonw_ping": func(buf *bytes.Buffer, pr *output.Printing) output.PingWriter {
			return jsonw.NewPingWriter(buf, pr)
		},
		"csvw_ping_csv": func(buf *bytes.Buffer, pr *output.Printing) output.PingWriter {
			return csvw.NewPingWriter(buf, pr, csvw.Comma)
		},
		"csvw_ping_tsv": func(buf *bytes.Buffer, pr *output.Printing) output.PingWriter {
			return csvw.NewPingWriter(buf, pr, csvw.Tab)
		},
	}
	for name, newWriter := range pingWriters {
		t.Run(name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			w := newWriter(buf, newPrinting())
			src := &source.Source{Handle: "@test"}
			require.NoError(t, w.Open([]*source.Source{src}))
			require.NoError(t, w.Result(src, time.Second, err))
			require.NoError(t, w.Close())
			requireScrubbed(t, buf.String())
		})
	}
}
