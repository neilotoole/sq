package cli

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
)

func newTblCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tbl",
		Short: "Useful table actions (copy, truncate, drop)",
		Example: `  # Copy table actor to new table actor2
  $ sq tbl copy @sakila_sl3.actor actor2

  # Truncate table actor2
  $ sq tbl truncate @sakila_sl3.actor2

  # Drop table actor2
  $ sq tbl drop @sakila_sl3.actor2`,
	}

	markCommandGroup(cmd)
	return cmd
}

func newTblCopyCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:               "copy @HANDLE.TABLE NEWTABLE",
		Short:             "Make a copy of a table",
		Long:              `Make a copy of a table in the same database. The table data is also copied by default.`,
		Args:              validateTblCopyArgs,
		ValidArgsFunction: completeTblCopy,
		RunE:              execTblCopy,
		Example: `  # Copy table "actor" in @sakila_sl3 to new table "actor2"
  $ sq tbl copy @sakila_sl3.actor .actor2

  # Copy table "actor" in active src to table "actor2"
  $ sq tbl copy .actor .actor2

  # Copy table "actor" in active src to generated table name (e.g. "@sakila_sl3.actor_copy__1ae03e9b")
  $ sq tbl copy .actor

  # Copy table structure, but don't copy table data
  $ sq tbl copy --data=false .actor`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	schemas.add(cmd, tblCopyContracts, nil)
	cmd.Flags().Bool(flag.TblData, true, flag.TblDataUsage)

	return cmd
}

// validateTblCopyArgs checks the number and syntax of the args for
// "sq tbl copy".
func validateTblCopyArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 || len(args) > 2 {
		return errz.New("one or two table args required")
	}
	return validateTblArgs(cmd, args)
}

func execTblCopy(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)
	tblHandles, err := parseTableHandleArgs(ru.DriverRegistry, ru.Config.Collection, args)
	if err != nil {
		return err
	}

	if tblHandles[0].tbl == "" {
		return errz.Errorf("arg {%s} does not specify a table name", args[0])
	}

	switch len(tblHandles) {
	case 1:
		// Make a copy of the first tbl handle
		tblHandles = append(tblHandles, tblHandles[0])
		// But we can't copy the table to itself, so we create a new name
		tblHandles[1].tbl = stringz.UniqTableName(tblHandles[0].tbl + "_copy")
	case 2:
		if tblHandles[1].tbl == "" {
			tblHandles[1].tbl = stringz.UniqTableName(tblHandles[0].tbl + "_copy")
		}
	default:
		return errz.New("one or two table args required")
	}

	if tblHandles[0].src.Handle != tblHandles[1].src.Handle {
		return errz.Errorf("tbl copy only works on the same source, but got %s.%s --> %s.%s",
			tblHandles[0].handle, tblHandles[0].tbl,
			tblHandles[1].handle, tblHandles[1].tbl)
	}

	if tblHandles[0].tbl == tblHandles[1].tbl {
		return errz.Errorf("cannot copy table %s.%s to itself", tblHandles[0].handle, tblHandles[0].tbl)
	}

	if _, ok := tblHandles[0].drvr.(driver.SQLDriver); !ok {
		return errz.Errorf("driver type {%s} (%s) doesn't support dropping tables", tblHandles[0].src.Type(),
			tblHandles[0].src.Handle)
	}

	// Refuse a read-only source before anything opens it.
	if err = checkWritable(ru.DriverRegistry, tblHandles[0].src); err != nil {
		return err
	}

	copyData := true // copy data by default
	if cmdFlagChanged(cmd, flag.TblData) {
		copyData, err = cmd.Flags().GetBool(flag.TblData)
		if err != nil {
			return errz.Err(err)
		}
	}

	if err = applyCollectionOptions(cmd, ru.Config.Collection); err != nil {
		return err
	}

	var grip driver.Grip
	grip, err = ru.Grips.Open(ctx, tblHandles[0].src, driver.ModeReadWrite)
	if err != nil {
		return err
	}

	db, err := grip.DB(ctx)
	if err != nil {
		return err
	}

	fromTbl := tablefq.New(tblHandles[0].tbl)
	toTbl := tablefq.New(tblHandles[1].tbl)

	bar := progress.FromContext(ctx).NewWaiter("Copy table")
	// Use the grip's driver: unlike the registry's, it can name the source's
	// schema override in its statements.
	copied, err := grip.SQLDriver().CopyTable(ctx, db, fromTbl, toTbl, copyData)
	bar.Stop()
	if err != nil {
		return errz.Wrapf(err, "failed tbl copy %s.%s --> %s.%s",
			tblHandles[0].handle, tblHandles[0].tbl,
			tblHandles[1].handle, tblHandles[1].tbl)
	}

	return ru.Writers.Tbl.Copied(newTblCopyResult(
		tblHandles[0].src.Handle, // Not tblHandle.handle, which can be "@active".
		tblHandles[0].tbl,
		tblHandles[1].tbl,
		copyData,
		copied,
	))
}

func newTblTruncateCmd(schemas commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "truncate @HANDLE.TABLE|.TABLE",
		Short: "Truncate one or more tables",
		Long: `Truncate one or more tables. Note that this command
only applies to SQL sources.`,
		Args: validateTblArgs,
		RunE: execTblTruncate,
		ValidArgsFunction: (&handleTableCompleter{
			onlySQL: true,
		}).complete,
		Example: `  # truncate table "actor"" in source @sakila_sl3
  $ sq tbl truncate @sakila_sl3.actor

  # truncate table "payment"" in the active src
  $ sq tbl truncate .payment

  # truncate multiple tables
  $ sq tbl truncate .payment @sakila_sl3.actor`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	schemas.add(cmd, tblTruncateContracts, nil)

	return cmd
}

func execTblTruncate(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)
	tblHandles, err := parseTableHandleArgs(ru.DriverRegistry, ru.Config.Collection, args)
	if err != nil {
		return err
	}

	if err = checkTblHandlesWritable(ru.DriverRegistry, tblHandles); err != nil {
		return err
	}

	if err = applyCollectionOptions(cmd, ru.Config.Collection); err != nil {
		return err
	}

	return truncateTables(ctx, ru.SecretRegistry, ru.Writers.Tbl, tblHandles)
}

// truncateTables truncates each of tblHandles in turn, stopping at the first
// that fails. It reports each truncated table to w, including those truncated
// before a failure. A failed write doesn't stop it: that error is returned
// only if every table was truncated.
func truncateTables(ctx context.Context, reg *secret.Registry, w output.TblWriter, tblHandles []tblHandle) error {
	var err, writeErr error
	for _, tblH := range tblHandles {
		if !tblH.drvr.DriverMetadata().IsSQL {
			err = errz.Errorf("driver {%s} for source %s doesn't support truncate",
				tblH.drvr.DriverMetadata().Type, tblH.src.Handle)
			break
		}

		var affected int64
		bar := progress.FromContext(ctx).NewWaiter("Truncate table")
		affected, err = truncateTable(ctx, reg, tblH.drvr.(driver.SQLDriver), tblH.src, tblH.tbl)
		bar.Stop()
		if err != nil {
			break
		}

		wErr := w.Truncated(newTblTruncateResult(tblH.src.Handle, tblH.tbl, affected))
		if writeErr == nil {
			writeErr = wErr
		}
	}

	if wErr := w.TruncateDone(); writeErr == nil {
		writeErr = wErr
	}

	// Don't combine the errors. If writeErr is a closed stdout, PrintError
	// would then print neither on Windows. Elsewhere, a closed stdout takes
	// precedence over err anyway: see brokenPipeEndsProcess.
	if err != nil {
		return err
	}
	return writeErr
}

// truncateTable truncates table tbl of src, using drvr. A driver's Truncate
// opens src itself, rather than using a grip, so truncateTable first
// resolves src's secret placeholders via reg, as opening a grip does. The
// stored src is unchanged.
func truncateTable(ctx context.Context, reg *secret.Registry, drvr driver.SQLDriver, src *source.Source,
	tbl string,
) (affected int64, err error) {
	if src, err = driver.ResolveSourceSecrets(ctx, reg, src); err != nil {
		return 0, err
	}
	return drvr.Truncate(ctx, src, tbl, true)
}

// newTblCopyResult builds the copy result passed to the output writer.
// RowsAffected is nil when data was not copied or the driver cannot report
// a row count.
func newTblCopyResult(handle, fromTbl, toTbl string, copyData bool, copied int64) output.TblCopyResult {
	result := output.TblCopyResult{Target: handle, FromTable: fromTbl, ToTable: toTbl, DataCopied: copyData}
	if copyData && copied != dialect.RowsAffectedUnsupported {
		result.RowsAffected = &copied
	}
	return result
}

// newTblTruncateResult builds the truncate result passed to the output
// writer. RowsAffected is nil when the driver cannot report a row count.
func newTblTruncateResult(handle, tbl string, affected int64) output.TblTruncateResult {
	result := output.TblTruncateResult{Target: handle, Table: tbl}
	if affected != dialect.RowsAffectedUnsupported {
		result.RowsAffected = &affected
	}
	return result
}

func newTblDropCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "drop @HANDLE.TABLE",
		Short: "Drop one or more tables",
		Long: `Drop one or more tables. Note that this command
only applies to SQL sources.`,
		RunE: execTblDrop,
		ValidArgsFunction: (&handleTableCompleter{
			onlySQL: true,
		}).complete,
		Example: `  # drop table "actor" in src @sakila_sl3
  $ sq tbl drop @sakila_sl3.actor

  # drop table "payment"" in the active src
  $ sq tbl drop .payment

  # drop multiple tables
  $ sq tbl drop .payment @sakila_sl3.actor`,
	}

	return cmd
}

func execTblDrop(cmd *cobra.Command, args []string) (err error) {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)
	var tblHandles []tblHandle
	tblHandles, err = parseTableHandleArgs(ru.DriverRegistry, ru.Config.Collection, args)
	if err != nil {
		return err
	}

	if err = checkTblHandlesWritable(ru.DriverRegistry, tblHandles); err != nil {
		return err
	}

	if err = applyCollectionOptions(cmd, ru.Config.Collection); err != nil {
		return err
	}

	for _, tblH := range tblHandles {
		if _, ok := tblH.drvr.(driver.SQLDriver); !ok {
			return errz.Errorf("driver type {%s} (%s) doesn't support dropping tables", tblH.src.Type(), tblH.src.Handle)
		}

		var grip driver.Grip
		if grip, err = ru.Grips.Open(ctx, tblH.src, driver.ModeReadWrite); err != nil {
			return err
		}

		var db *sql.DB
		if db, err = grip.DB(ctx); err != nil {
			return err
		}

		targetTbl := tablefq.New(tblH.tbl)
		bar := progress.FromContext(ctx).NewWaiter("Drop table")
		// As for tbl copy, use the grip's driver, not tblH.drvr.
		err = grip.SQLDriver().DropTable(cmd.Context(), db, targetTbl, false)
		bar.Stop()
		if err != nil {
			return err
		}

		fmt.Fprintf(ru.Out, "Dropped table %s.%s\n", tblH.src.Handle, tblH.tbl)
	}

	return nil
}

// validateTblArgs checks that there's at least one arg, and that each names a
// table. It's a cobra.PositionalArgs, so that --jsonschema can check the args
// without loading the config.
func validateTblArgs(_ *cobra.Command, args []string) error {
	_, err := splitTableHandleArgs(args)
	return err
}

// splitTableHandleArgs splits each arg into its handle, which is empty for an
// arg such as ".TABLE", and its table. The src and drvr fields of the returned
// elements aren't set: see parseTableHandleArgs.
func splitTableHandleArgs(args []string) ([]tblHandle, error) {
	if len(args) == 0 {
		return nil, errz.New(msgInvalidArgs)
	}

	// We iterate over the args several times, because we want
	// to present error checks consistently.
	tblHandles := make([]tblHandle, len(args))
	for i, arg := range args {
		handle, tbl, err := source.ParseTableHandle(arg)
		if err != nil {
			return nil, err
		}
		tblHandles[i] = tblHandle{handle: handle, tbl: tbl}
	}

	for i := range tblHandles {
		if tblHandles[i].tbl == "" {
			return nil, errz.Errorf("arg[%d] {%s} doesn't specify a table", i, args[i])
		}
	}
	return tblHandles, nil
}

// parseTableHandleArgs parses args of the form:
//
//	@HANDLE1.TABLE1 .TABLE2 .TABLE3 @HANDLE2.TABLE4 .TABLEN
//
// It returns a slice of tblHandle, one for each arg. If an arg
// does not have a HANDLE, the active src is assumed: it's an error
// if no active src. It is also an error if len(args) is zero.
func parseTableHandleArgs(dp driver.Provider, coll *source.Collection, args []string) ([]tblHandle, error) {
	tblHandles, err := splitTableHandleArgs(args)
	if err != nil {
		return nil, err
	}

	activeSrc := coll.Active()
	for i := range tblHandles {
		if tblHandles[i].handle == "" {
			// It's a table name without a handle, so we use the active src
			if activeSrc == nil {
				return nil, errz.Errorf("arg[%d] {%s} doesn't specify a handle and there's no active source",
					i, args[i])
			}

			tblHandles[i].handle = activeSrc.Handle
		}

		src, err := coll.Get(tblHandles[i].handle)
		if err != nil {
			return nil, err
		}

		drvr, err := dp.DriverFor(src.Type())
		if err != nil {
			return nil, err
		}

		tblHandles[i].src = src
		tblHandles[i].drvr = drvr
	}

	return tblHandles, nil
}

// checkTblHandlesWritable invokes checkWritable for each of tblHandles'
// sources. It checks them all before the caller writes to any, so that a
// command naming several tables doesn't modify some of them and then refuse
// one on a read-only source.
func checkTblHandlesWritable(dp driver.Provider, tblHandles []tblHandle) error {
	for _, tblH := range tblHandles {
		if err := checkWritable(dp, tblH.src); err != nil {
			return err
		}
	}
	return nil
}

// tblHandle represents a @HANDLE.TABLE, with the handle's associated
// src and driver.
type tblHandle struct {
	drvr   driver.Driver
	src    *source.Source
	handle string
	tbl    string
}
