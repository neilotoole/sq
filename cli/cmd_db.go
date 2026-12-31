package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// newDBCmd returns the parent of the db commands. It's hidden because we don't
// want to encourage its use, but the commands still work.
func newDBCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "db",
		Short:   "Useful database actions",
		Hidden:  true,
		Example: `  # TBD`,
	}

	markCommandGroup(cmd)
	return cmd
}

// resolveToolCmdSource resolves any ${scheme:path} placeholders in
// src.Location, returning a clone if resolution occurred. The db commands
// construct external tool invocations (pg_dump etc.) directly from
// src.Location, bypassing Grips.doOpen, which performs this resolution for
// the query path. Every db command must call this before handing src to a
// tool command builder: forgetting it hands the tool the literal
// placeholder text.
func resolveToolCmdSource(cmd *cobra.Command, src *source.Source) (*source.Source, error) {
	ru := run.FromContext(cmd.Context())
	if _, err := ru.DriverRegistry.DriverFor(src.Type()); err != nil {
		return nil, err // The location can't be checked without it.
	}
	return driver.ResolveSourceSecrets(cmd.Context(), ru.SecretRegistry, src)
}
