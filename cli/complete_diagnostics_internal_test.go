package cli

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/run"
)

// TestCompletionFlagSet catches new flag types that the probe needs to support.
func TestCompletionFlagSet(t *testing.T) {
	t.Parallel()

	var check func(*cobra.Command)
	check = func(cmd *cobra.Command) {
		probe := &cobra.Command{}
		probe.Flags().AddFlagSet(completionFlagSet(cmd))
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			got := probe.Flags().Lookup(f.Name)
			require.NotNil(t, got, "%s --%s (%s)", cmd.CommandPath(), f.Name, f.Value.Type())
			require.NotSame(t, f, got)
			require.NotSame(t, f.Value, got.Value)
			require.Equal(t, f.Value.Type(), got.Value.Type())
			require.Equal(t, f.Shorthand, got.Shorthand)
			require.Equal(t, f.NoOptDefVal, got.NoOptDefVal)
			_, registered := probe.GetFlagCompletionFunc(f.Name)
			require.False(t, registered, "%s --%s", cmd.CommandPath(), f.Name)
		})
		for _, child := range cmd.Commands() {
			check(child)
		}
	}
	check(newCommandTree(&run.Run{}))
}

func TestCompletionProbeFlagTypes(t *testing.T) {
	t.Parallel()

	// Check the registry against pflag's type names, including types only
	// used by applications embedding sq.
	fs := pflag.NewFlagSet("host", pflag.ContinueOnError)
	for typ, register := range probeFlags {
		register(fs, &pflag.Flag{Name: typ})
		require.Equal(t, typ, fs.Lookup(typ).Value.Type())
	}
}

func TestCheckCompletionFlags(t *testing.T) {
	t.Parallel()

	root := &cobra.Command{Use: "sq"}
	mono := root.PersistentFlags().BoolP("monochrome", "M", false, "")
	workers := root.PersistentFlags().Uint("host-workers", 3, "")
	cmd := &cobra.Command{Use: "slq"}
	root.AddCommand(cmd)
	args := cmd.Flags().StringArray("arg", nil, "")
	require.NoError(t, cmd.RegisterFlagCompletionFunc("arg", completeNone))
	require.NoError(t, cmd.Flags().Set("arg", "original"))
	// A flag added to this command instance won't exist on a rebuilt tree.
	limit := cmd.Flags().Int("limit", 0, "")

	require.Empty(t, checkCompletionFlags(cmd, []string{"-M", "--arg=a", "--arg=b", "--limit=1"}, ""))
	require.Empty(t, checkCompletionFlags(cmd, []string{"--host-workers", "2"}, ""))
	require.Equal(t, uint(3), *workers)
	require.False(t, root.PersistentFlags().Changed("host-workers"))
	require.Equal(t, "invalid value for --limit", checkCompletionFlags(cmd, []string{"--limit=x"}, ""))
	require.Equal(t, []string{"original"}, *args)
	require.True(t, cmd.Flags().Changed("arg"))
	require.Zero(t, *limit)
	require.False(t, cmd.Flags().Changed("limit"))
	require.False(t, *mono)
	require.False(t, root.PersistentFlags().Changed("monochrome"))
	_, ok := cmd.GetFlagCompletionFunc("arg")
	require.True(t, ok)
}

func TestNeedsCompletionFlagProbe(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		finished []string
		word     string
		want     bool
	}{
		{name: "bare_flag_name", word: "--dr"},
		{name: "bare_shorthand", word: "-d"},
		{name: "lone_dash_operand", finished: []string{"-"}, word: "--dr"},
		{name: "operand_with_equals", word: "path=value"},
		{name: "attached_value", word: "--driver=po", want: true},
		{name: "attached_short_value", word: "-d=po", want: true},
		{name: "earlier_flag", finished: []string{"--monochrome"}, word: "--dr", want: true},
		{name: "separate_value", finished: []string{"--driver"}, word: "po", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, needsCompletionFlagProbe(tc.finished, tc.word))
		})
	}
}
