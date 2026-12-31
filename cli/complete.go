package cli

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/pprofile"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/mysql"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/timez"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

var OptShellCompletionTimeout = options.NewDuration(
	"shell-completion.timeout",
	nil,
	time.Millisecond*500,
	"Shell completion timeout",
	`How long shell completion should wait before giving up. This can become relevant
when shell completion inspects a source's metadata, e.g. to offer a list of
tables in a source.`,
)

var OptShellCompletionLog = options.NewBool(
	"shell-completion.log",
	nil,
	false,
	"Enable logging of shell completion activity",
	`Enable logging of shell completion activity. This is really only useful for
debugging shell completion functionality. It's disabled by default, because it's
frequently the case that shell completion handlers will trigger work (such as
inspecting the schema) that doesn't complete by the shell completion timeout.
This can result in the logs being filled with uninteresting junk when the
timeout triggers logging of errors.`,
)

var OptShellCompletionGroupFilter = options.NewBool(
	"shell-completion.group-filter",
	nil,
	true,
	"Shell completion initial source suggestions from active group only",
	`When true, shell completion initially suggests only sources within the active
group. When false, all sources are suggested. However, note that if the user
continues to input a source handle that is outside the active group, completion
will suggest all matching sources, regardless of this option's value.`,
)

// completionFunc is a shell completion function.
type completionFunc func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective)

var (
	_ completionFunc = completeDriverType
	_ completionFunc = completeIngestDriverType
	_ completionFunc = completeSLQ
	_ completionFunc = (*handleTableCompleter)(nil).complete
)

// completeStrings completes a flag value from a fixed slice of strings. It is
// for flag values only, not positional args: a flag takes a single value
// regardless of how many positional args precede it, so there's no positional
// cap to apply (cf. completeHandle, whose maxVals cap is meaningful only for
// positional completion). The candidates are returned in the given order.
func completeStrings(a ...string) completionFunc {
	return func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return a, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder
	}
}

// completeBool returns "true" and "false".
func completeBool(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return []string{"true", "false"}, cobra.ShellCompDirectiveNoFileComp
}

// completeNone is a completionFunc for a flag whose value is inherently
// free-form, so there's nothing to enumerate (e.g. a variable name the user
// invents, an arbitrary literal). It offers no candidates but, unlike leaving
// the flag without a completion func, suppresses cobra's default filename
// completion, which would be meaningless noise for such a value.
func completeNone(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveNoFileComp
}

// completeHandle is a completionFunc that suggests handles. It is for
// positional completion: maxVals caps the number of positional args the
// command takes, and completion is suppressed once that many are present
// (set to 0 for no cap). For flag-value completion use completeHandleFlag,
// which has no positional cap.
func completeHandle(maxVals int, includeActive bool) completionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if maxVals > 0 && len(args) >= maxVals {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		ru := getRun(cmd)
		handles := ru.Config.Collection.Handles()
		handles = lo.Reject(handles, func(item string, _ int) bool {
			return !strings.HasPrefix(item, toComplete)
		})
		handles = maybeFilterHandlesByActiveGroup(ru, toComplete, handles)

		slices.Sort(handles) // REVISIT: what's the logic for sorting or not?
		handles, _ = lo.Difference(handles, args)

		if includeActive && ru.Config.Collection.Active() != nil {
			handles = append([]string{source.ActiveHandle}, handles...)
		}

		return handles, cobra.ShellCompDirectiveNoFileComp
	}
}

// completeHandleFlag is the flag-value counterpart to completeHandle. It
// suggests source handles for a flag value (e.g. --src), with no positional
// cap: completeHandle's maxVals gates on len(args), the positional args, which
// is correct for positional completion but would wrongly suppress a flag's
// value once enough positionals are present. A flag takes a single value
// regardless of preceding positionals.
func completeHandleFlag(includeActive bool) completionFunc {
	return completeHandle(0, includeActive)
}

// completeCatalog is a completionFunc that suggests catalogs.
// If srcArgPos >= 0 and in the range of the cmd args, then
// that value is used to determine the source handle. Typically the
// src handle is the first arg, but it could be elsewhere.
// For example, arg[0] below is @sakila, thus srcArgPos should be 0:
//
//	$ sq db dump @sakila --catalog [COMPLETE]
//
// If srcArgPos < 0, the catalogs for the active source are suggested.
func completeCatalog(srcArgPos int) completionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		log, ru := lg.From(cmd), getRun(cmd)
		if err := preRun(cmd, ru, true); err != nil {
			lg.Unexpected(log, err)
			return nil, cobra.ShellCompDirectiveError
		}

		var (
			ctx  = cmd.Context()
			coll = ru.Config.Collection
			src  *source.Source
			err  error
		)

		if srcArgPos >= 0 && srcArgPos < len(args) {
			if src, err = coll.Get(args[srcArgPos]); err != nil {
				lg.Unexpected(log, err)
				return nil, cobra.ShellCompDirectiveError
			}
		}

		if src == nil {
			if src = coll.Active(); src == nil {
				log.Debug("No active source, so no catalog completions")
				return nil, cobra.ShellCompDirectiveError
			}
		}

		db, drvr, err := ru.DB(ctx, src, driver.ModeReadOnly)
		if err != nil {
			lg.Unexpected(log, err)
			return nil, cobra.ShellCompDirectiveError
		}

		catalogs, err := drvr.ListCatalogs(ctx, db)
		if err != nil {
			lg.Unexpected(log, err)
			return nil, cobra.ShellCompDirectiveError
		}

		catalogs = lo.Filter(catalogs, func(catalog string, _ int) bool {
			return strings.HasPrefix(catalog, toComplete)
		})

		slices.Sort(catalogs)
		return catalogs, cobra.ShellCompDirectiveNoFileComp
	}
}

// completeGroup is a completionFunc that suggests groups.
// The max arg is the maximum number of completions. Set to 0
// for no limit.
func completeGroup(maxVals int) completionFunc {
	return func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		if maxVals > 0 && len(args) >= maxVals {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		ru := getRun(cmd)
		groups := ru.Config.Collection.Groups()
		groups, _ = lo.Difference(groups, args)
		groups = lo.Uniq(groups)
		slices.Sort(groups)

		return groups, cobra.ShellCompDirectiveNoFileComp
	}
}

// completeHandleOrGroup returns the matching list of handles+groups.
func completeHandleOrGroup(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	switch {
	case toComplete == "":
		items, _ := completeHandle(0, true)(cmd, args, toComplete)
		groups, _ := completeGroup(0)(cmd, args, toComplete)
		items = append(items, groups...)
		items = lo.Uniq(items)
		return items, cobra.ShellCompDirectiveNoFileComp
	case toComplete == "/":
		return []string{}, cobra.ShellCompDirectiveNoFileComp
	case toComplete[0] == '@':
		return completeHandle(0, true)(cmd, args, toComplete)
	case source.IsValidGroup(toComplete):
		return completeGroup(0)(cmd, args, toComplete)
	default:
		return nil, cobra.ShellCompDirectiveError
	}
}

// completeSLQ is a completionFunc that completes SLQ queries.
// The completion functionality is rudimentary: it only
// completes the "table select" segment (that is, the @HANDLE.NAME)
// segment.
func completeSLQ(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) != 0 {
		return nil, cobra.ShellCompDirectiveError
	}

	c := &handleTableCompleter{}
	return c.complete(cmd, args, toComplete)
}

// completeDriverType is a completionFunc that suggests drivers.
func completeDriverType(cmd *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	ru := getRun(cmd)
	if ru.Grips == nil {
		if err := preRun(cmd, ru, true); err != nil {
			lg.Unexpected(lg.From(cmd), err)
			return nil, cobra.ShellCompDirectiveError
		}
	}

	drivers := ru.DriverRegistry.Drivers()
	types := make([]string, len(drivers))
	for i, drvr := range ru.DriverRegistry.Drivers() {
		types[i] = string(drvr.DriverMetadata().Type)
	}

	return types, cobra.ShellCompDirectiveNoFileComp
}

// completeIngestDriverType is a completionFunc that suggests the drivers
// that can read piped input, for --ingest.driver: the document drivers, and
// SQLite and DuckDB, whose database file can be piped in. A client/server
// driver can't, and offering one led to an error that didn't say why. See
// readsStdin and #1709.
func completeIngestDriverType(cmd *cobra.Command, args []string, toComplete string) ([]string,
	cobra.ShellCompDirective,
) {
	types, directive := completeDriverType(cmd, args, toComplete)
	if directive == cobra.ShellCompDirectiveError {
		return types, directive
	}
	ru := getRun(cmd)
	stdinTypes := make([]string, 0, len(types))
	for _, typ := range types {
		if readsStdin(ru.DriverRegistry, drivertype.Type(typ)) {
			stdinTypes = append(stdinTypes, typ)
		}
	}
	return stdinTypes, directive
}

// completeOptKey is a completionFunc that completes keys for options.Opt.
// If flag.ConfigSrc is set on cmd, the returned completions are limited to
// Opt keys appropriate to that source. For example, if the source is Excel,
// then "driver.csv.delim" won't be offered.
func completeOptKey(cmd *cobra.Command, _ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	ru := getRun(cmd)
	opts := ru.OptionsRegistry.VisibleOpts(ru.Config.Options)
	allKeys := lo.Map(opts, func(opt options.Opt, _ int) string { return opt.Key() })
	keys := allKeys

	if cmdFlagChanged(cmd, flag.ConfigSrc) {
		// If using with --src, then we only want to show the opts
		// that apply to that source.
		handle, err := cmd.Flags().GetString(flag.ConfigSrc)
		if err != nil {
			return nil, cobra.ShellCompDirectiveError
		}

		src, err := ru.Config.Collection.Get(handle)
		if err != nil {
			return nil, cobra.ShellCompDirectiveError
		}

		opts = filterOptionsForSrc(src.Type(), opts...)
		keys = lo.Map(opts, func(item options.Opt, _ int) string {
			return item.Key()
		})

		if cmdFlagIsSetTrue(cmd, flag.ConfigDelete) {
			if len(src.Options) == 0 {
				// Nothing to delete
				return nil, cobra.ShellCompDirectiveError
			}

			// There are options to delete
			return src.Options.Keys(), cobra.ShellCompDirectiveDefault
		}
	}

	if cmdFlagIsSetTrue(cmd, flag.ConfigDelete) {
		// At this stage, we have to offer all opts, because the user
		// input could become: $ sq config set -D ingest.header --src @csv
		return allKeys, cobra.ShellCompDirectiveDefault
	}

	keys = lo.Filter(keys, func(item string, _ int) bool {
		return strings.HasPrefix(item, toComplete)
	})

	if len(keys) == 0 && len(toComplete) > 0 {
		lg.From(cmd).Warn("Invalid option key", lga.Key, toComplete)
		return nil, cobra.ShellCompDirectiveError
	}

	return keys, cobra.ShellCompDirectiveNoFileComp
}

// completeOptValue is a completionFunc that completes values for options.Opt.
// It expects that args[0] is a valid Opt key.
func completeOptValue(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) != 1 {
		return nil, cobra.ShellCompDirectiveError
	}

	ru := getRun(cmd)
	opt := ru.OptionsRegistry.Get(args[0])
	if opt == nil {
		lg.From(cmd).Warn("Invalid option key", lga.Key, args[0])
		return nil, cobra.ShellCompDirectiveError
	}

	// With --src, offer no values for an option that sq config set rejects
	// for the source: a base-only option, or another driver's (see #2103).
	if cmdFlagChanged(cmd, flag.ConfigSrc) {
		if handle, err := cmd.Flags().GetString(flag.ConfigSrc); err == nil {
			if src, err := ru.Config.Collection.Get(handle); err == nil &&
				(!opt.HasTag(options.TagSource) || isOtherDriverOpt(src.Type(), opt)) {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
		}
	}

	var a []string
	directive := cobra.ShellCompDirectiveNoFileComp
	switch opt.(type) {
	case options.String:
		switch opt.Key() {
		case OptLogFile.Key():
			// We return the default directive, so that the shell will offer
			// regular ol' file completion.
			return a, cobra.ShellCompDirectiveDefault
		case OptDatetimeFormat.Key(), OptTimeFormat.Key(), OptDateFormat.Key():
			return timez.NamedLayouts(), cobra.ShellCompDirectiveNoFileComp
		case pprofile.OptMode.Key():
			// REVISIT: We really need a generic mechanism for this.
			return pprofile.Modes(), cobra.ShellCompDirectiveNoFileComp
		case csv.OptDelim.Key():
			a = csv.NamedDelims()
			directive |= cobra.ShellCompDirectiveKeepOrder
		case mysql.OptTinyint1As.Key():
			a = mysql.Tinyint1AsValues()
		case OptTheme.Key():
			a = newThemeLoader(ru).Names()
		case OptThemeMode.Key():
			a = []string{themeModeAuto, themeModeDark, themeModeLight}
		}

	case LogLevelOpt:
		a = []string{slog.LevelDebug.String(), slog.LevelInfo.String(), slog.LevelWarn.String(), slog.LevelError.String()}
	case format.Opt:
		switch opt.Key() {
		case OptErrorFormat.Key(), OptLogFormat.Key():
			a = []string{string(format.Text), string(format.JSON)}
		default:
			a = stringz.Strings(format.All())
		}
	case options.Bool:
		a = []string{"true", "false"}
	default:
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	a = lo.Filter(a, func(item string, _ int) bool {
		return strings.HasPrefix(item, toComplete)
	})

	return a, directive
}

// completeTblCopy is a completionFunc for the "tbl copy" command.
func completeTblCopy(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	// Example invocation:
	//
	//  sq tbl copy @sakila_sl3.actor .new_table
	//
	// Note that the second arg can only be a table name (and
	// not a @HANDLE.TABLE), and it must also be a _new_ table
	// (because we can't copy over an existing table), thus
	// we only suggest "." for the second arg, forcing the user
	// to supply the rest of that new table name.
	switch len(args) {
	case 0:
		c := &handleTableCompleter{onlySQL: true}
		return c.complete(cmd, args, toComplete)
	case 1:
		return []string{"."}, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
	default:
		return nil, cobra.ShellCompDirectiveError
	}
}

// activeSchemaCompleter encapsulates completion for flag.ActiveSchema.
// The completionFunc is activeSchemaCompleter.complete.
//
// Example usage:
//
//	# Only schema
//	$ sq --src.schema information_schema '.tables'
//
//	# Using catalog.schema
//	$ sq --src.schema postgres.information_schema '.tables'
//
// Note that some drivers don't support the catalog mechanism (e.g. SQLite).
//
// The returned slice contains the names of the schemas in the source, followed
// by the names of the catalogs (suffixed with a period, e.g. "sakila.", so
// that the user can complete the catalog.schema input, e.g. "sakila.public").
// For example:
//
//	information_schema		<-- this a schema in the active source
//	pg_catalog
//	public
//	sakila.								<-- note the trailing period, this is a catalog
//	customers.
//	postgres.
//
// If toComplete already contains a period (e.g. "sakila."), then the
// returned slice contains only the matching catalog-qualified schemas,
// e.g. "sakila.public", "sakila.information_schema", etc.
//
// Note the field activeSchemaCompleter.activeSourceFunc. This func is used to
// determine the source to act against. This is configurable because some commands
// may honor a flag (flag.ActiveSrc), but a different flag (or even cmd args)
// could also be used. Func getActiveSourceViaFlag is one such func impl. When
// that is used, if the command has flag.ActiveSrc set, it is honored. Otherwise,
// the config's active source is used. For example:
//
//	$ sq --src @sakila/pg12 --src.schema postgres.information_schema '.tables'
//
// Note also: if the targeted source is not SQL (e.g. CSV), an error is returned.
type activeSchemaCompleter struct {
	// activeSourceFunc is a function that returns the active source.
	// Typically the active source comes from the config, but it can also
	// be supplied via other means, e.g. flag.ActiveSrc or a command arg.
	activeSourceFunc func(cmd *cobra.Command, args []string) (*source.Source, error)
}

func (c activeSchemaCompleter) complete(cmd *cobra.Command, args []string, toComplete string,
) ([]string, cobra.ShellCompDirective) {
	const baseDirective = cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveKeepOrder

	log, ru := lg.From(cmd), getRun(cmd)
	if err := preRun(cmd, ru, true); err != nil {
		lg.Unexpected(log, err)
		return nil, cobra.ShellCompDirectiveError
	}

	src, err := c.activeSourceFunc(cmd, args)
	if err != nil {
		lg.Unexpected(log, err)
		return nil, cobra.ShellCompDirectiveError
	}

	if src == nil {
		log.Debug("No active source, thus no completion for flag", lga.Flag, flag.ActiveSrc)
		return nil, cobra.ShellCompDirectiveError
	}

	// If toComplete contains a period, then we extract the part before
	// the period into inputCatalog.
	var inputCatalog string
	if toComplete != "" {
		if strings.ContainsRune(toComplete, '.') {
			// User has supplied a catalog.schema (or at least a "catalog.")
			parts := strings.Split(toComplete, ".")
			if len(parts) > 2 {
				return nil, cobra.ShellCompDirectiveError
			}
			inputCatalog = parts[0]
			if inputCatalog == "" {
				// User supplied input of the form ".schema" (leading period),
				// which is invalid.
				return nil, cobra.ShellCompDirectiveError
			}
			src.Catalog = inputCatalog
		}
	}

	if ok, _ := isSQLDriver(ru, src.Handle); !ok {
		// Not a SQL driver, completion is N/A.
		return nil, cobra.ShellCompDirectiveError
	}

	drvr, err := ru.DriverRegistry.SQLDriverFor(src.Type())
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	// We don't want the user to wait around forever for
	// shell completion, so we set a timeout. Typically
	// this is something like 500ms.
	ctx, cancelFn := context.WithTimeout(cmd.Context(), OptShellCompletionTimeout.Get(ru.Config.Options))
	defer cancelFn()

	grip, err := ru.Grips.Open(ctx, src, driver.ModeReadOnly)
	if err != nil {
		lg.Unexpected(log, err)
		return nil, cobra.ShellCompDirectiveError
	}

	db, err := grip.DB(ctx)
	if err != nil {
		lg.Unexpected(log, err)
		return nil, cobra.ShellCompDirectiveError
	}

	defer lg.WarnIfCloseError(log, lgm.CloseDB, db)

	a, err := drvr.ListSchemas(ctx, db)
	if err != nil {
		lg.Unexpected(log, err)
		return nil, cobra.ShellCompDirectiveError
	}

	if len(a) == 0 {
		return nil, cobra.ShellCompDirectiveError
	}

	if inputCatalog != "" {
		// We have a catalog, so we need to prepend it to each
		// schema name.
		for i := range a {
			a[i] = inputCatalog + "." + a[i]
		}

		a = lo.Filter(a, func(item string, _ int) bool {
			return strings.HasPrefix(item, toComplete)
		})

		return a, baseDirective
	}

	if drvr.Dialect().Catalog {
		var catalogs []string
		if catalogs, err = drvr.ListCatalogs(ctx, db); err != nil {
			// We continue even if an error occurs.
			log.Warn("List catalogs", lga.Err, err)
		}

		for i := range catalogs {
			a = append(a, catalogs[i]+".")
		}
	}

	a = lo.Filter(a, func(item string, _ int) bool {
		return strings.HasPrefix(item, toComplete)
	})

	for i := range a {
		// If any of the completions has a trailing period (i.e. they've
		// only typed the catalog name), then we need cobra.ShellCompDirectiveNoSpace,
		// because the user has more typing to do to complete the catalog.schema.
		if strings.HasSuffix(a[i], ".") {
			return a, baseDirective | cobra.ShellCompDirectiveNoSpace
		}
	}

	return a, baseDirective
}

// getActiveSourceViaFlag returns the active source, either from the
// config or from flag.ActiveSrc. This function is intended for use
// with activeSchemaCompleter.activeSourceFunc.
func getActiveSourceViaFlag(cmd *cobra.Command, _ []string) (*source.Source, error) {
	if !cmdFlagChanged(cmd, flag.ActiveSrc) {
		// User has not supplied --src, so we'll use the
		// config's active source.
		return getRun(cmd).Config.Collection.Active(), nil
	}

	handle, err := cmd.Flags().GetString(flag.ActiveSrc)
	if err != nil {
		return nil, err
	}

	var src *source.Source
	if src, err = getRun(cmd).Config.Collection.Get(handle); err != nil {
		return nil, err
	}

	return src, nil
}

// getSchemaTargetViaQuery returns the source that --src.schema applies to for
// a query command: the --src source, or, for an SLQ query in args, the source
// that querySources.schemaTarget picks. For sq sql, or if args don't hold a
// complete SLQ query, it returns the same as getActiveSourceViaFlag. This
// function is intended for use with activeSchemaCompleter.activeSourceFunc.
func getSchemaTargetViaQuery(cmd *cobra.Command, args []string) (*source.Source, error) {
	active, err := getActiveSourceViaFlag(cmd, args)
	if err != nil || cmdFlagChanged(cmd, flag.ActiveSrc) || cmd.Name() == "sql" || len(args) == 0 {
		return active, err
	}

	slq, err := buildSLQ(args)
	if err != nil {
		return active, nil //nolint:nilerr // The query is incomplete.
	}
	qs, err := newQuerySources(slq)
	if err != nil || qs.joinWithoutTable {
		return active, nil //nolint:nilerr // The query is incomplete or invalid.
	}

	ru := getRun(cmd)
	target, targetErr := qs.schemaTarget(ru.Config.Collection, active)
	if targetErr == nil && target == active {
		return active, nil
	}

	// Check the rest of the query as if its unknown sources exist. One may exist
	// only when the query runs, as @stdin does. Otherwise, targetErr reports it.
	coll := ru.Config.Collection.Clone()
	for _, handle := range qs.reads {
		if !coll.IsExistingSource(handle) {
			if err = coll.Add(&source.Source{Handle: handle}); err != nil {
				return nil, err
			}
		}
	}
	if err = libsq.CheckSLQ(cmd.Context(), &libsq.QueryContext{Collection: coll}, slq); err != nil {
		return active, nil //nolint:nilerr // The query is invalid.
	}
	return target, targetErr
}

// getActiveSourceViaArgs returns the active source, either from the
// config or from the handle in the first cmd arg. This function is intended
// for use with activeSchemaCompleter.activeSourceFunc.
func getActiveSourceViaArgs(cmd *cobra.Command, args []string) (*source.Source, error) {
	if len(args) == 0 {
		// No args supplied, so we'll use the config's active source.
		return getRun(cmd).Config.Collection.Active(), nil
	}

	handle := args[0]
	return getRun(cmd).Config.Collection.Get(handle)
}

// handleTableCompleter encapsulates completion of a handle
// ("@sakila_sl3"), table (".actor"), or @HANDLE.TABLE
// ("@sakila_sl3.actor"). Its complete method is a completionFunc.
type handleTableCompleter struct {
	// address formats selectors for commands that accept quoted table names.
	address func(handle, table string) string

	// onlySQL, when true, filters out non-SQL sources.
	onlySQL bool

	// handleRequired, when true, means that only @HANDLE.TABLE
	// suggestions are offered. That is, naked .TABLE suggestions
	// will not be offered.
	handleRequired bool

	// max indicates the maximum number of completions
	// to offer. Use 0 to indicate no limit. Frequently this
	// is set to 1 to if the command accepts only one argument.
	max int
}

// complete is the completionFunc for handleTableCompleter.
func (c *handleTableCompleter) complete(cmd *cobra.Command, args []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	ru := getRun(cmd)
	if err := preRun(cmd, ru, true); err != nil {
		lg.Unexpected(lg.From(cmd), err)
		return nil, cobra.ShellCompDirectiveError
	}

	// We don't want the user to wait around forever for
	// shell completion, so we set a timeout. Typically
	// this is something like 500ms.
	ctx, cancelFn := context.WithTimeout(cmd.Context(), OptShellCompletionTimeout.Get(ru.Config.Options))
	defer cancelFn()

	if c.max > 0 && len(args) >= c.max {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	if toComplete == "" {
		if c.handleRequired {
			return c.completeHandle(ctx, ru, args, toComplete)
		}
		return c.completeEither(ctx, ru, args, toComplete)
	}

	// There's some input. We expect the input to be of the
	// form "@handle" or ".table". That is, the input should
	// start with either '@' or '.'.
	switch toComplete[0] {
	default:
		// User input was something other than '@' or '.'
		return nil, cobra.ShellCompDirectiveError
	case '@':
		return c.completeHandle(ctx, ru, args, toComplete)
	case '.':
		if c.handleRequired {
			return nil, cobra.ShellCompDirectiveError
		}
		return c.completeTableOnly(ctx, ru, args, toComplete)
	}
}

func (c *handleTableCompleter) tableSuggestions(handle string, tables []string, prefix string) []string {
	var suggestions []string
	for _, table := range tables {
		raw := handle + "." + table
		addr := raw
		if c.address != nil {
			addr = c.address(handle, table)
		}
		if strings.HasPrefix(addr, prefix) || strings.HasPrefix(raw, prefix) {
			suggestions = append(suggestions, addr)
		}
	}
	return suggestions
}

// completeTableOnly returns suggestions given input beginning with
// a period. Effectively this is completion for tables in the
// active src.
func (c *handleTableCompleter) completeTableOnly(ctx context.Context, ru *run.Run, _ []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	activeSrc := ru.Config.Collection.Active()
	if activeSrc == nil {
		lg.FromContext(ctx).Error("Active source is nil")
		return nil, cobra.ShellCompDirectiveError
	}

	if c.onlySQL {
		isSQL, err := isSQLDriver(ru, activeSrc.Handle)
		if err != nil {
			lg.Unexpected(lg.FromContext(ctx), err)
			return nil, cobra.ShellCompDirectiveError
		}
		if !isSQL {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
	}

	tables, err := getTableNamesForHandle(ctx, ru, activeSrc.Handle)
	if err != nil {
		lg.Unexpected(lg.FromContext(ctx), err)
		return nil, cobra.ShellCompDirectiveError
	}

	return c.tableSuggestions("", tables, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// completeHandle returns suggestions given input beginning with
// a '@'. The returned suggestions could be @HANDLE, or @HANDLE.TABLE.
func (c *handleTableCompleter) completeHandle(ctx context.Context, ru *run.Run, _ []string,
	toComplete string,
) ([]string, cobra.ShellCompDirective) {
	// We're dealing with a handle.

	// But we could be dealing with just the handle ("@sakila_sl3")
	// or a @HANDLE.TABLE ("@sakila_sl3.actor").
	if handle, _, ok := strings.Cut(toComplete, "."); ok {
		// A partial quoted selector can itself contain dots.
		var err error
		if c.address != nil {
			err = source.ValidHandle(handle)
		} else {
			_, _, err = source.ParseTableHandle(strings.TrimSuffix(toComplete, "."))
			if strings.Count(toComplete, ".") > 1 {
				return nil, cobra.ShellCompDirectiveError
			}
		}
		if err != nil {
			lg.Unexpected(lg.FromContext(ctx), err)
			return nil, cobra.ShellCompDirectiveError
		}

		if c.onlySQL {
			var isSQL bool
			isSQL, err = isSQLDriver(ru, handle)
			if err != nil {
				lg.Unexpected(lg.FromContext(ctx), err)
				return nil, cobra.ShellCompDirectiveError
			}

			if !isSQL {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
		}

		tables, err := getTableNamesForHandle(ctx, ru, handle)
		if err != nil {
			lg.Unexpected(lg.FromContext(ctx), err)
			return nil, cobra.ShellCompDirectiveError
		}

		return c.tableSuggestions(handle, tables, toComplete), cobra.ShellCompDirectiveNoFileComp
	}

	handles := ru.Config.Collection.Handles()
	handles = append([]string{source.ActiveHandle}, handles...)
	// Else, we're dealing with just a handle so far
	var matchingHandles []string
	for _, handle := range handles {
		if strings.HasPrefix(handle, toComplete) {
			if c.onlySQL {
				isSQL, err := isSQLDriver(ru, handle)
				if err != nil {
					lg.Unexpected(lg.FromContext(ctx), err)
					return nil, cobra.ShellCompDirectiveError
				}
				if !isSQL {
					continue
				}
			}

			matchingHandles = append(matchingHandles, handle)
		}
	}

	matchingHandles = maybeFilterHandlesByActiveGroup(ru, toComplete, matchingHandles)

	switch len(matchingHandles) {
	default:
		return matchingHandles, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
	case 0:
		return nil, cobra.ShellCompDirectiveNoFileComp
	case 1:
		// Only one handle match, so we will present that complete
		// handle, plus a suggestion (@HANDLE.TABLE) for each of the tables
		// for that handle
	}

	tables, err := getTableNamesForHandle(ctx, ru, matchingHandles[0])
	if err != nil {
		// This means that we aren't able to get metadata for this source.
		// This could be because the source is temporarily offline. The
		// best we can do is just to return the handle, without the tables.
		lg.WarnIfError(lg.FromContext(ctx), "Get metadata", err)
		return matchingHandles, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
	}

	matchingHandles = append(matchingHandles, c.tableSuggestions(matchingHandles[0], tables, "")...)
	return matchingHandles, cobra.ShellCompDirectiveNoFileComp
}

// completeEither returns a union of all handles plus the tables from the active source.
func (c *handleTableCompleter) completeEither(ctx context.Context, ru *run.Run,
	_ []string, _ string,
) ([]string, cobra.ShellCompDirective) {
	var suggestions []string

	// There's no input yet.
	// Therefore we want to return a union of all handles
	// plus the tables from the active source.
	activeSrc := ru.Config.Collection.Active()
	if activeSrc != nil {
		var activeSrcTables []string
		isSQL, err := isSQLDriver(ru, activeSrc.Handle)
		if err != nil {
			lg.Unexpected(lg.FromContext(ctx), err)
			return nil, cobra.ShellCompDirectiveError
		}

		if !c.onlySQL || isSQL {
			activeSrcTables, err = getTableNamesForHandle(ctx, ru, activeSrc.Handle)
			if err != nil {
				// This can happen if the active source is offline.
				// Log the error, but continue below, because we still want to
				// list the handles.
				lg.FromContext(ctx).Warn("completion: failed to get table metadata from active source",
					lga.Err, err, lga.Src, activeSrc)
			}
		}

		suggestions = append(suggestions, c.tableSuggestions("", activeSrcTables, "")...)
	}

	handleFilter := getActiveGroupHandleFilterPrefix(ru)
	for _, src := range ru.Config.Collection.Sources() {
		if c.onlySQL {
			isSQL, err := isSQLDriver(ru, src.Handle)
			if err != nil {
				lg.Unexpected(lg.FromContext(ctx), err)
				return nil, cobra.ShellCompDirectiveError
			}
			if !isSQL {
				continue
			}
		}

		if strings.HasPrefix(src.Handle, handleFilter) {
			suggestions = append(suggestions, src.Handle)
		}
	}

	return suggestions, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
}

func isSQLDriver(ru *run.Run, handle string) (bool, error) {
	src, err := ru.Config.Collection.Get(handle)
	if err != nil {
		return false, err
	}

	drvr, err := ru.DriverRegistry.DriverFor(src.Type())
	if err != nil {
		return false, err
	}

	return drvr.DriverMetadata().IsSQL, nil
}

func getTableNamesForHandle(ctx context.Context, ru *run.Run, handle string) ([]string, error) {
	src, err := ru.Config.Collection.Get(handle)
	if err != nil {
		return nil, err
	}

	db, drvr, err := ru.DB(ctx, src, driver.ModeReadOnly)
	if err != nil {
		return nil, err
	}

	return drvr.ListTableNames(ctx, db, src.Schema, true, true)
}

// maybeFilterHandlesByActiveGroup filters the supplied handles by
// active group, if appropriate.
func maybeFilterHandlesByActiveGroup(ru *run.Run, toComplete string, suggestions []string) []string {
	if groupPrefix := getActiveGroupHandleFilterPrefix(ru); groupPrefix != "" {
		if strings.HasPrefix(groupPrefix, toComplete) {
			suggestions = lo.Filter(suggestions, func(handle string, _ int) bool {
				return strings.HasPrefix(handle, groupPrefix)
			})
		}
	}
	return suggestions
}

// getActiveGroupHandleFilterPrefix returns a prefix that can be used
// to filter handles that should be returned. For example, if the active
// group is "prod", then the returned prefix is "@prod/". Empty
// string indicates no filter.
func getActiveGroupHandleFilterPrefix(ru *run.Run) string {
	if ru == nil || ru.Config == nil {
		return ""
	}

	groupOnly := OptShellCompletionGroupFilter.Get(ru.Config.Options)
	if !groupOnly {
		return ""
	}

	activeGroup := ru.Config.Collection.ActiveGroup()
	if activeGroup == "" || activeGroup == "/" {
		return ""
	}

	return "@" + activeGroup + "/"
}
