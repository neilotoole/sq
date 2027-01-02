package cli_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestCmdConfigGetVerboseIsSet verifies that "sq config get KEY -v" and
// "sq config set KEY [VAL|-D] -v" report is_set correctly in JSON and YAML,
// for both base config and source config. See #2102.
func TestCmdConfigGetVerboseIsSet(t *testing.T) {
	t.Parallel()

	type verboseOpt struct {
		Value        any `json:"value"         yaml:"value"`
		DefaultValue any `json:"default_value" yaml:"default_value"`
		// IsSet is a pointer so that a missing is_set field fails the
		// test, rather than decoding as false.
		IsSet *bool `json:"is_set" yaml:"is_set"`
	}

	testCases := []struct {
		opt     options.Opt
		name    string
		srcArgs []string // Args selecting the source config, if any.
		setVal  string
	}{
		{name: "base", opt: driver.OptConnMaxOpen, setVal: "5"},
		{name: "src", opt: csv.OptDelim, srcArgs: []string{"--" + flag.ConfigSrc, "@actor"}, setVal: "semi"},
	}

	for _, tc := range testCases {
		for _, format := range []string{"json", "yaml"} {
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				t.Parallel()

				ctx := context.Background()
				key := tc.opt.Key()
				wantDefault := fmt.Sprint(tc.opt.GetAny(nil))

				tr := testrun.New(ctx, t, nil).Hush()
				fp := proj.Abs(sakila.PathCSVActor)
				require.NoError(t, tr.Exec("add", fp, "--handle=@actor"))

				// exec runs "sq config ARGS... -v --FORMAT", with the
				// source config args inserted after the subcommand, and
				// returns the decoded output.
				exec := func(sub string, args ...string) verboseOpt {
					t.Helper()
					tr = testrun.New(ctx, t, tr)
					all := append([]string{"config", sub}, tc.srcArgs...)
					all = append(all, args...)
					all = append(all, "-v", "--"+format)
					require.NoError(t, tr.Exec(all...))

					var got verboseOpt
					if format == "json" {
						tr.Bind(&got)
					} else {
						tr.BindYAML(&got)
					}
					require.NotNil(t, got.IsSet, "is_set missing from output")
					require.Equal(t, wantDefault, fmt.Sprint(got.DefaultValue))
					return got
				}

				got := exec("get", key)
				require.False(t, *got.IsSet, "unset opt")
				require.Equal(t, wantDefault, fmt.Sprint(got.Value))

				got = exec("set", key, tc.setVal)
				require.True(t, *got.IsSet, "after set")
				require.Equal(t, tc.setVal, fmt.Sprint(got.Value))

				got = exec("get", key)
				require.True(t, *got.IsSet, "set opt")
				require.Equal(t, tc.setVal, fmt.Sprint(got.Value))

				got = exec("set", key, "-D")
				require.False(t, *got.IsSet, "after delete")
				require.Equal(t, wantDefault, fmt.Sprint(got.Value))

				got = exec("get", key)
				require.False(t, *got.IsSet, "deleted opt")
				require.Equal(t, wantDefault, fmt.Sprint(got.Value))
			})
		}
	}
}
