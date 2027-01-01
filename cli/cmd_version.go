package cli

import (
	"context"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/cli/versioncheck"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

func newVersionCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Show version info",
		Long: `Show version info.

Use --check to look up the latest release now. If the lookup fails, the command
fails. In JSON and YAML output, "latest_version" is null unless --check is set.

Without --check, sq doesn't look for a new release unless you ask it to. To
have "sq version" and other commands tell you about new releases, run:

  $ sq config set version.notify true

Use --verbose, or --json or --yaml for more detail.

Before upgrading, check the changelog: https://sq.io/changelog`,
		RunE: execVersion,
		Args: cobra.NoArgs,
		Example: `  # Show version
  $ sq version
  sq v0.57.0

  # Look up the latest release
  $ sq version --check
  sq v0.57.0    Update available: v0.58.0

  # Verbose output
  $ sq version --check -v
  sq v0.57.0
  Version:               v0.57.0
  Commit:                #4e176716
  Timestamp:             2023-06-21T11:39:39Z
  Latest version:        v0.58.0 available
  Upgrade:               brew upgrade sq
  Version notices:       off
  JSON Schema revision:  rev1
  JSON Schema catalog:   https://sq.io/jsonschema/rev1/schemacatalog.json
  Host:                  darwin arm64 | Darwin 22.5.0 | macOS 13.4
  [...]

  # JSON output, including the latest version
  $ sq version --check -j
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
  v0.57.0

  # Get just the latest release
  $ sq version --check -j | jq -r .latest_version
  v0.58.0`,
	}

	cmd.Flags().Bool(flag.VersionCheck, false, flag.VersionCheckUsage)
	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)

	schemas.add(cmd, versionContracts, nil)
	return cmd
}

// OptVersionNotify turns notices about new releases on or off. If it's off, sq
// looks up the latest release only for "sq version --check".
var OptVersionNotify = options.NewBool(
	"version.notify",
	nil,
	false,
	"Tell you about new sq releases",
	`Tell you when there's a new release of sq. When true, sq looks up the latest
release at most once a day, while a command runs in a terminal. The default is
false: sq only checks when you run "sq version --check".`,
)

// reasonDevBuild is why a development build doesn't look up the latest release
// by itself: its version can't be compared properly with a release.
const reasonDevBuild = "development build"

// versionIsTerminal is a seam for testing.
var versionIsTerminal = termz.IsTerminal

// versionChannel returns the way sq was installed. It's a seam for testing.
var versionChannel = func() versioncheck.Channel {
	return versioncheck.DetectChannel(versioncheck.HostProbe())
}

func execVersion(cmd *cobra.Command, _ []string) error {
	ru := run.FromContext(cmd.Context())
	bi := buildinfo.Get()

	o, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}

	check, _ := cmd.Flags().GetBool(flag.VersionCheck)
	ui, err := versionUpdateInfo(cmd.Context(), ru, bi.Version, versionLookup{
		check:   check,
		text:    !isFormat(getFormat(cmd, o), format.JSON, format.YAML),
		verbose: OptVerbose.Get(o),
		notify:  OptVersionNotify.Get(o),
	})
	if err != nil {
		return err
	}

	return ru.Writers.Version.Version(bi, ui, hostinfo.Get())
}

// versionLookup holds the inputs to versionUpdateInfo.
type versionLookup struct {
	// check is true for "sq version --check".
	check bool
	// text is true for text output, as opposed to JSON or YAML.
	text bool
	// verbose is true for verbose output.
	verbose bool
	// notify is the value of OptVersionNotify.
	notify bool
}

// versionUpdateInfo looks up the latest release for "sq version". Without
// --check, it makes a request only if the user has turned on notices, and only
// when a person is likely to read the result. A version piped to a script, as
// in "sq version | awk '{print $2}'", stays "sq vX.Y.Z". JSON and YAML have a
// latest version only with --check, so that a script's result doesn't depend on
// whether there was an earlier lookup. An error is returned only if --check
// fails.
func versionUpdateInfo(ctx context.Context, ru *run.Run, version string, in versionLookup,
) (ui output.UpdateInfo, err error) {
	ui.Hint = versioncheck.UpgradeHint(versionChannel())
	ui.Notify, ui.Check = in.notify, in.check

	// Blocked is set even with --check, because it describes automatic checks.
	isDev := versioncheck.IsDevVersion(version)
	if ui.Notify {
		switch {
		case isDev:
			ui.Blocked = reasonDevBuild
		case versioncheck.IsCI(os.Getenv):
			ui.Blocked = "CI"
		case !versionIsTerminal(ru.Stdout):
			ui.Blocked = "output is not a terminal"
		}
	}

	switch {
	case in.check:
		ui.Latest, err = ru.UpdateChecker.Latest(ctx, versioncheck.ModeFetch, version, versioncheck.ExplicitTimeout)
	case !ui.Notify, isDev, !in.text:
	case ui.Blocked == "":
		ui.Latest, err = ru.UpdateChecker.Latest(ctx, versioncheck.ModeCacheOrFetch, version, versioncheck.VersionTimeout)
	case in.verbose:
		ui.Latest, err = ru.UpdateChecker.Latest(ctx, versioncheck.ModeCacheOnly, version, 0)
	}
	return ui, err
}

func isFormat(fm format.Format, fms ...format.Format) bool {
	return slices.Contains(fms, fm)
}
