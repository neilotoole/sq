package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

const (
	flagMigrateAll    = "all"
	flagMigrateDryRun = "dry-run"
	flagMigrateYes    = "yes"
)

func newConfigKeyringMigrateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate [@HANDLE]",
		Args:  cobra.RangeArgs(0, 1),
		Short: "Migrate the secrets in sq.yml to the keyring",
		Long: `For each source (or one specified by handle), move each secret in
its location from sq.yml to an entry in the OS keyring. In sq.yml, a
${keyring:<id>} placeholder for that entry takes its place. The rest of
the location stays the same.

A secret is a password or an access token. For a database server, it's
anything that "sq ls -v" masks.

A source is skipped if its location has no secret. It's also skipped if
sq can't tell if the location has a secret, or which part it is, or if
sq would read the location differently with a placeholder in it. In those two
cases the secret stays in sq.yml, and the output always lists the
source. Other skipped sources are listed only with --verbose or, for
--json, with --dry-run.

Use --dry-run to preview without making any changes. Use --yes to skip
the confirmation prompt.`,
		RunE: execConfigKeyringMigrate,
		// migrate's optional arg is a source handle (not a keyring path),
		// so it completes handles, like the other handle-taking commands.
		ValidArgsFunction: completeHandle(1, true),
		Example: `  # Preview the migration
  $ sq config keyring migrate --all --dry-run

  # Migrate every source without prompting
  $ sq config keyring migrate --all --yes

  # Migrate a single source
  $ sq config keyring migrate @sakila/pg`,
	}
	cmd.Flags().Bool(flagMigrateAll, false, "Migrate every source")
	cmd.Flags().Bool(flagMigrateDryRun, false, "Show planned changes, make no writes")
	cmd.Flags().Bool(flagMigrateYes, false, "Skip the confirmation prompt")
	addKeyringFormatFlags(cmd)
	// migrate rewrites sq.yml (unlike the other keyring subcommands, which
	// touch only the keyring), so it takes the config lock and runs against
	// a freshly-reloaded config, like rm and the other config writers.
	cmdMarkRequiresConfigLock(cmd)
	return cmd
}

type migratePlan struct {
	src        *source.Source
	preview    location.Loc // with "<new-id>" for each new ID
	reason     string       // populated when skipped
	secretLeft bool         // skipped, and there can be a secret in the location
}

// skipRow returns the writer row for a plan that's skipped.
func (p migratePlan) skipRow() output.KeyringMigrateRow {
	return output.KeyringMigrateRow{
		Handle:     p.src.Handle,
		Status:     output.KeyringMigrateStatusSkip,
		Reason:     p.reason,
		SecretLeft: p.secretLeft,
	}
}

func execConfigKeyringMigrate(cmd *cobra.Command, args []string) error {
	ru := run.FromContext(cmd.Context())
	ctx := cmd.Context()

	if len(args) == 0 && !cmdFlagIsSetTrue(cmd, flagMigrateAll) {
		return errz.New("specify @HANDLE or --all")
	}

	srcs, err := selectMigrateSources(ru, args)
	if err != nil {
		return err
	}

	plans := buildMigratePlans(srcs)

	dryRun := cmdFlagIsSetTrue(cmd, flagMigrateDryRun)
	if dryRun {
		return ru.Writers.Keyring.Migrate(planRowsForReport(plans), true)
	}

	// Non-dry-run: print the plan in text mode so the user can see what
	// will happen before the prompt. In JSON mode, skip the pre-prompt
	// preview — the consumer reads a single envelope after apply.
	if outputFormatIsJSON(ru) {
		// JSON: skip preview, skip confirmation prompt, apply directly.
		// JSON callers are non-interactive; --yes is implied.
		rows, err := applyMigratePlans(ctx, ru, plans)
		for _, p := range plans {
			// There was no preview to show these.
			if p.secretLeft {
				rows = append(rows, p.skipRow())
			}
		}
		writerErr := ru.Writers.Keyring.Migrate(rows, false)
		if err != nil {
			return err
		}
		return writerErr
	}

	// Nothing actionable (e.g. a collection of file sources with no inline
	// credentials): report and stop without prompting or applying.
	actionable := 0
	for _, p := range plans {
		if p.reason == "" {
			actionable++
		}
	}
	if actionable == 0 {
		return ru.Writers.Keyring.Migrate(planRowsForReport(plans), true)
	}

	if err := ru.Writers.Keyring.Migrate(planRowsForReport(plans), true); err != nil {
		return err
	}

	if !cmdFlagIsSetTrue(cmd, flagMigrateYes) {
		ok, err := promptYesNo(ctx, ru.Stdin, ru.Out, "Proceed with migration?")
		if err != nil {
			return err
		}
		if !ok {
			// Declining is a deliberate non-success: nothing is migrated, so
			// exit non-zero (like apt/dnf "Abort.") rather than report success.
			return errz.New("migration cancelled")
		}
	}

	rows, applyErr := applyMigratePlans(ctx, ru, plans)
	if writerErr := ru.Writers.Keyring.Migrate(rows, false); writerErr != nil && applyErr == nil {
		return writerErr
	}
	return applyErr
}

func selectMigrateSources(ru *run.Run, args []string) ([]*source.Source, error) {
	if len(args) == 1 {
		s, err := ru.Config.Collection.Get(args[0])
		if err != nil {
			return nil, err
		}
		return []*source.Source{s}, nil
	}
	return ru.Config.Collection.Sources(), nil
}

func buildMigratePlans(srcs []*source.Source) []migratePlan {
	out := make([]migratePlan, 0, len(srcs))
	for _, s := range srcs {
		plan := migratePlan{src: s}
		refs, _ := s.Location.Refs() // If there's an error, previewKeyringMove returns it too.
		var moved bool
		var err error
		plan.preview, moved, err = previewKeyringMove(s.Location)
		switch {
		case err != nil:
			plan.reason, plan.secretLeft = err.Error(), true
		case moved:
		case len(refs) > 0:
			plan.reason = "already has a placeholder"
		default:
			plan.reason = "no secret to migrate"
		}
		out = append(out, plan)
	}
	return out
}

// planRowsForReport converts plans into writer rows for a dry-run /
// pre-apply preview: each plan is either a "skip" with a reason or a
// "planned" migration.
func planRowsForReport(plans []migratePlan) []output.KeyringMigrateRow {
	rows := make([]output.KeyringMigrateRow, 0, len(plans))
	for _, p := range plans {
		if p.reason != "" {
			rows = append(rows, p.skipRow())
			continue
		}
		rows = append(rows, output.KeyringMigrateRow{
			Handle:  p.src.Handle,
			Status:  output.KeyringMigrateStatusPlanned,
			Preview: p.preview.Display(),
		})
	}
	return rows
}

// applyMigratePlans performs the migration atomically. It writes every
// eligible source's keyring entries and rewrites its Location in memory,
// then saves the config exactly once. If any step fails (minting an ID,
// writing the keyring, or the single config save), the whole batch is
// rolled back: every keyring entry written this run is deleted, every
// Location is restored, and the config is left untouched. So a run is
// all-or-nothing; a failure migrates no sources. Skipped plans don't
// appear in the result because they were already reported during the
// plan phase.
func applyMigratePlans(ctx context.Context, ru *run.Run, plans []migratePlan) (
	[]output.KeyringMigrateRow, error,
) {
	var entries newKeyringEntries

	// done tracks each source whose Location was rewritten in memory, so a
	// later failure can roll the whole batch back.
	type applied struct {
		src *source.Source
		old location.Loc
	}
	var done []applied

	rollbackAll := func() {
		for _, a := range done {
			a.src.Location = a.old
		}
		entries.rollBack(ctx)
	}

	// failAll rolls the batch back and reports every eligible source as
	// failed (rolled back): migration is all-or-nothing, so on any failure
	// nothing is persisted.
	failAll := func(cause string) ([]output.KeyringMigrateRow, error) {
		rollbackAll()
		rows := make([]output.KeyringMigrateRow, 0, len(done))
		for _, p := range plans {
			if p.reason != "" {
				continue
			}
			rows = append(rows, output.KeyringMigrateRow{
				Handle: p.src.Handle,
				Status: output.KeyringMigrateStatusFailed,
				Error:  "rolled back: " + cause,
			})
		}
		return rows, errz.Errorf(
			"migration failed and was rolled back; no sources were changed: %s", cause,
		)
	}

	for _, p := range plans {
		if p.reason != "" {
			continue
		}
		moved, err := entries.moveSecrets(ctx, p.src.Location)
		if err != nil {
			return failAll("write keyring for " + p.src.Handle + ": " + err.Error())
		}
		done = append(done, applied{src: p.src, old: p.src.Location})
		p.src.Location = moved
	}

	if len(done) == 0 {
		// Nothing was eligible (e.g. JSON mode on an all-skipped collection,
		// where the text-mode short-circuit doesn't apply): don't rewrite
		// sq.yml for a no-op.
		return nil, nil
	}

	if err := ru.ConfigStore.Save(ctx, ru.Config); err != nil {
		return failAll("save config: " + err.Error())
	}

	rows := make([]output.KeyringMigrateRow, 0, len(done))
	for _, a := range done {
		rows = append(rows, output.KeyringMigrateRow{
			Handle:      a.src.Handle,
			Status:      output.KeyringMigrateStatusMigrated,
			NewLocation: a.src.Location.Display(),
		})
	}
	return rows, nil
}

// outputFormatIsJSON reports whether the resolved output format is JSON,
// whether selected via the --json flag or the config "format" option. It
// must agree with the writer selection in newWriters, which keys off the
// same resolved format (see getFormat): whenever the JSON keyring writer
// is in play, the command must behave non-interactively.
func outputFormatIsJSON(ru *run.Run) bool {
	if ru == nil || ru.Config == nil {
		return false
	}
	return getFormat(ru.Cmd, ru.Config.Options) == format.JSON
}

// promptYesNo writes prompt to out and reads a single y/n response from in.
// "y"/"yes" returns true; "n"/"no", or an empty line accepting the [y/N]
// default, returns false. Matching is case-insensitive and trims surrounding
// whitespace. Any other input is an error (it does not retry), as is EOF with
// no answer given, so the caller exits non-zero rather than treating it as a
// silent "no". If ctx is canceled, it returns the cancellation error.
func promptYesNo(ctx context.Context, in io.Reader, out io.Writer, prompt string) (bool, error) {
	if ctx.Err() != nil {
		// Don't show the prompt.
		return false, errz.Err(context.Cause(ctx))
	}

	fmt.Fprintf(out, "%s [y/N] ", prompt)
	line, err := awaitInput(ctx, func() (string, error) { return bufio.NewReader(in).ReadString('\n') })
	if ctx.Err() != nil {
		// End the prompt's line, so that the error is on a line of its own.
		fmt.Fprintln(out)
		return false, errz.Err(context.Cause(ctx))
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}

	resp := strings.TrimSpace(line)
	switch strings.ToLower(resp) {
	case "y", "yes":
		return true, nil
	case "n", "no":
		return false, nil
	case "":
		// An empty line (the user pressed Enter) accepts the [y/N] default
		// of No. An empty read at EOF means no answer was given at all.
		if errors.Is(err, io.EOF) {
			return false, errz.New("no response to prompt")
		}
		return false, nil
	default:
		return false, errz.Errorf("unrecognized response to prompt: %q", resp)
	}
}
