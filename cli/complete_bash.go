package cli

import (
	_ "embed"
	"io"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// completeBashFix is a shell function that replaces one in Cobra's bash
// completion script. See the comments in the file. It can go when Cobra's own
// version passes TestCompletionBash_WordBreaks. As of v1.10.2, it doesn't, and
// https://github.com/spf13/cobra/pull/2614 would fix only part of it.
//
//go:embed complete_bash.sh
var completeBashFix string

// fixBashCompletion changes Cobra's "completion bash" command to add
// completeBashFix to the end of the script. Call it after root's
// InitDefaultCompletionCmd method.
func fixBashCompletion(root *cobra.Command) {
	cmd, _, err := root.Find([]string{"completion", "bash"})
	if err != nil || cmd.Name() != "bash" {
		return
	}

	runE := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := runE(cmd, args); err != nil {
			return err
		}
		_, err := io.WriteString(cmd.OutOrStdout(), "\n"+completeBashFix)
		return errz.Err(err)
	}
}
