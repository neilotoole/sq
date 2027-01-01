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
In a terminal, the output notes if a new version of sq is available. To find
out, sq looks up the latest release at most once a day. It makes no request
when the output is piped, in CI, or with --json or --yaml. Some builds and
installs never check: use --verbose to see whether yours does.

Use --check to look up the latest release now. If the lookup fails, the command
fails. In JSON and YAML output, "latest_version" is null unless --check is set.

To turn off update checks, set SQ_NO_UPDATE_CHECK=1, or run:

  $ sq config set update.check false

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
  Upgrade:               brew upgrade sq
  Update check:          on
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

  # Look up the latest release now, even when piped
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

// OptUpdateCheck turns automatic update checks on or off.
var OptUpdateCheck = options.NewBool(
	"update.check",
	nil,
	true,
	"Check for new sq releases",
	`Check for new sq releases. When true, sq looks up the latest release at
most once a day, when "sq version" or another command runs in a terminal.
After another command succeeds, sq shows a notice on stderr if there's a
new release. There's no request when the output is piped or in CI, or for
"sq version" with --json or --yaml. This option can't turn checks on for
builds and installs that never check, such as in Docker.
Setting envar SQ_NO_UPDATE_CHECK to any non-empty value also turns checks off.
"sq version --check" looks up the latest release regardless of this option.`,
)

// versionIsTerminal is a seam for testing.
var versionIsTerminal = termz.IsTerminal

// versionChannel returns the way sq was installed, and whether it's running in
// a container. It's a seam for testing.
var versionChannel = func() (ch versioncheck.Channel, inContainer bool) {
	p := versioncheck.HostProbe()
	return versioncheck.DetectChannel(p), versioncheck.InContainer(p)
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
		optOn:   OptUpdateCheck.Get(o),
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
	// optOn is the value of OptUpdateCheck.
	optOn bool
}

// versionUpdateInfo looks up the latest release for "sq version", making a
// request only when a person is likely to read the result. A version piped
// to a script, as in "sq version | awk '{print $2}'", stays "sq vX.Y.Z". JSON
// and YAML have a latest version only with --check, so that a script's result
// doesn't depend on whether there was an earlier lookup. An error is returned
// only if --check fails.
func versionUpdateInfo(ctx context.Context, ru *run.Run, version string, in versionLookup,
) (ui output.UpdateInfo, err error) {
	ch, inContainer := versionChannel()
	ui.Hint = versioncheck.UpgradeHint(ch)

	// Off is set even with --check, because it describes automatic checks.
	ui.Off = versionOffReason(version, ch, inContainer, in.optOn)
	allowed := ui.Off == ""
	if allowed {
		switch {
		case versioncheck.IsCI(os.Getenv):
			ui.Off = "CI"
		case !versionIsTerminal(ru.Stdout):
			ui.Off = "output is not a terminal"
		}
	}

	switch {
	case in.check:
		ui.Latest, err = ru.UpdateChecker.Latest(ctx, versioncheck.ModeFetch, version, versioncheck.ExplicitTimeout)
	case !allowed, !in.text:
	case ui.Off == "":
		ui.Latest, err = ru.UpdateChecker.Latest(ctx, versioncheck.ModeCacheOrFetch, version, versioncheck.VersionTimeout)
	case in.verbose:
		ui.Latest, err = ru.UpdateChecker.Latest(ctx, versioncheck.ModeCacheOnly, version, 0)
	}
	return ui, err
}

// versionOffReason returns why automatic update checks are off, or empty if
// they're on. The build decides first, then the user.
func versionOffReason(version string, ch versioncheck.Channel, inContainer, optOn bool) string {
	if ok, reason := versioncheck.BuildAllows(buildinfo.UpdateCheck, version, ch, inContainer); !ok {
		return reason
	}
	if ok, reason := versioncheck.UserAllows(os.Getenv, optOn); !ok {
		return reason
	}
	return ""
}

func isFormat(fm format.Format, fms ...format.Format) bool {
	return slices.Contains(fms, fm)
}
