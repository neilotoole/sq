package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/updatecheck"
)

func newVersionCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Show version info",
		Long: `Show version info.
The output notes if a new version of sq is available.

Use --verbose, or --json or --yaml for more detail.

Before upgrading, check the changelog: https://sq.io/changelog`,
		RunE: execVersion,
		Args: cobra.NoArgs,
		Example: `  # Show version (note that an update is available)
  $ sq version
  sq v0.57.0    Update available: v0.58.0

  # Verbose output
  $ sq version -v
  sq v0.57.0
  Version:               v0.57.0
  Commit:                #4e176716
  Timestamp:             2023-06-21T11:39:39Z
  Latest version:        v0.58.0 available
  JSON Schema revision:  rev1
  JSON Schema catalog:   https://sq.io/jsonschema/rev1/schemacatalog.json
  Host:                  darwin arm64 | Darwin 22.5.0 | macOS 13.4
  [...]

  # JSON output
  $ sq version -j
  {
    "version": "v0.57.0",
    "commit": "4e176716",
    "timestamp": "2023-06-21T11:39:39Z",
    "latest_version": "v0.58.0",
    "jsonschema": {
      "revision": "rev1",
      "catalog": "https://sq.io/jsonschema/rev1/schemacatalog.json",
      "global": {
        "error": "https://sq.io/jsonschema/rev1/error.schema.json"
      }
    },
    "host": {
      "platform": "darwin",
      "arch": "arm64",
      "kernel": "Darwin",
      "kernel_version": "22.5.0",
      "variant": "macOS",
      "variant_version": "13.4"
    }
  }

  # Extract just the semver string
  $ sq version -j | jq -r .version
  v0.57.0`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)

	schemas.add(cmd, versionContracts, nil)
	return cmd
}

func execVersion(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())

	// We'd like to display that there's an update available, but we don't
	// want to wait around long for that. The timeout is short so that
	// "sq version" returns quickly even with low/slow/no-connectivity.
	//
	// See also: https://github.com/neilotoole/sq/issues/531
	latestVersion := updatecheck.FetchLatestWithWait(cmd.Context(), ru.Files.CacheDir(), 500*time.Millisecond)

	return ru.Writers.Version.Version(buildinfo.Get(), latestVersion, hostinfo.Get())
}
