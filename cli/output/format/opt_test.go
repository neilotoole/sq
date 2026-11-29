package format_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/libsq/core/options"
)

// TestOptGetRawValue verifies that format.Opt.Get converts the raw string form
// that a config file yields. A Format value can only ever reach the config as
// a string, so without this, an unprocessed Options silently yields the
// default format. See #1209.
func TestOptGetRawValue(t *testing.T) {
	opt := format.NewOpt("f", nil, format.Text, nil, "", "")

	raw := options.Options{"f": "json"}
	require.Equal(t, format.JSON, opt.Get(raw),
		"Get must convert the raw string, not fall back to the default")

	reg := &options.Registry{}
	reg.Add(opt)
	processed, err := reg.Process(raw)
	require.NoError(t, err)
	require.Equal(t, format.JSON, opt.Get(processed),
		"Get must agree with itself on processed and unprocessed options")

	require.Equal(t, format.Text, opt.Get(options.Options{"f": "not-a-format"}),
		"an unconvertible value still yields the default")
}

// TestOptGetValidFn verifies that Opt.Get returns the default for a value
// that is a recognized format but that the Opt's validator rejects. A
// config's options are loaded without rejecting invalid values, so Get can
// see one that Process would refuse.
func TestOptGetValidFn(t *testing.T) {
	opt := format.NewOpt("f", nil, format.Text, func(f format.Format) error {
		if f == format.Text || f == format.JSON {
			return nil
		}
		return errors.New("only text or json")
	}, "", "")

	require.Equal(t, format.Text, opt.Get(options.Options{"f": "csv"}))
	require.Equal(t, format.Text, opt.Get(options.Options{"f": format.CSV}))
	require.Equal(t, format.JSON, opt.Get(options.Options{"f": "json"}))
}
