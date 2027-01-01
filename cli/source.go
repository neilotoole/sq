package cli

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// peekActiveSrc returns the source that determineSources will resolve as
// active, without opening any connection, reading stdin or mutating the
// collection. Returns nil if neither --src nor the collection's active source
// yields a known handle, or if the flag-named handle doesn't exist. Also
// returns nil if --src isn't given and stdin has input: determineSources then
// makes @stdin the active source, which isn't in the collection yet. Intended
// for preflight checks (e.g. --readonly + URL access_mode conflict
// detection) that must run before any pre-open inside determineSources.
// Stdin is checked again when determineSources reads it, so a caller that
// needs to know the active source for sure checks it again after that.
func peekActiveSrc(ru *run.Run) *source.Source {
	coll := ru.Config.Collection
	if cmdFlagChanged(ru.Cmd, flag.ActiveSrc) {
		h, _ := ru.Cmd.Flags().GetString(flag.ActiveSrc)
		s, _ := coll.Get(h)
		return s
	}
	if ru.Stdin != nil && !stdinIsScript(ru.Cmd) {
		// On a stat error, peek at the configured source, as before.
		// checkStdinSource reports the error, if nothing fails first.
		if fi, err := ru.Stdin.Stat(); err == nil && stdinHasInput(fi) {
			return nil
		}
	}
	return coll.Active()
}

// stdinHasInput reports whether fi, the stat of stdin, shows piped or
// redirected input. checkStdinSource reads stdin as a source only if so.
func stdinHasInput(fi os.FileInfo) bool {
	return os.ModeNamedPipe&fi.Mode() > 0 || fi.Size() > 0
}

// stdinIsScript returns true if cmd is like "sq sql --script -", which reads a SQL
// script from stdin, so stdin isn't a data source.
func stdinIsScript(cmd *cobra.Command) bool {
	if cmd == nil || cmd.Name() != "sql" {
		return false
	}
	fpath, err := cmd.Flags().GetString(flag.SQLScript)
	return err == nil && isStdinScript(fpath)
}

// checkWritable returns a driver.FeatureUnavailableError if the
// driver for src is read-only (driver.Metadata.ReadOnly). It consults only
// the driver metadata from dp, so it opens no grip and makes no network
// call. sq's write commands (--insert, "tbl copy", "tbl drop" and
// "tbl truncate") call it before they open the destination, so that a
// read-only destination is refused without connecting to it.
// libsq.DBWriter.Open has the same check, for library callers.
func checkWritable(dp driver.Provider, src *source.Source) error {
	drvr, err := dp.DriverFor(src.Type())
	if err != nil {
		return err
	}

	return drvr.DriverMetadata().CheckWritable(src.Handle)
}

// checkInsertDestWritable invokes checkWritable for the destination source
// named by the --insert flag of ru.Cmd, if the flag is set. The query
// commands call it before determineSources, which with --src.schema opens
// the source the flag applies to, so that a read-only destination is
// refused before any source is opened. As determineSources hasn't applied
// --src yet, the check does so for a destination given as @active. The
// document drivers (CSV, JSON, XLSX, etc.) are read-only: inserting into a
// document source would change at most its ingest cache, not the document. If
// the flag's value doesn't parse, or names an unknown source, it returns nil:
// the caller reports that error when it handles the flag.
func checkInsertDestWritable(ru *run.Run) error {
	if !cmdFlagChanged(ru.Cmd, flag.Insert) {
		return nil
	}
	insertTo, _ := ru.Cmd.Flags().GetString(flag.Insert)
	destHandle, _, err := source.ParseTableHandle(insertTo)
	if err != nil {
		return nil //nolint:nilerr // The caller reports the parse error.
	}
	if destHandle == source.ActiveHandle && cmdFlagChanged(ru.Cmd, flag.ActiveSrc) {
		destHandle, _ = ru.Cmd.Flags().GetString(flag.ActiveSrc)
	}
	destSrc, err := ru.Config.Collection.Get(destHandle)
	if err != nil {
		return nil //nolint:nilerr // The caller reports the unknown handle.
	}
	return checkWritable(ru.DriverRegistry, destSrc)
}

// determineSources figures out what the active source is
// from any combination of stdin, flags or cfg. It will
// mutate ru.Config.Collection as necessary. If requireActive
// is true, an error is returned if there's no active source.
// mode is the access mode for any source pre-open performed during
// resolution, i.e. the verifySourceCatalogSchema validation open
// triggered by --src.schema. It is read-only (the validation is a pure
// read); pass ModeReadOnlyExplicit when the user explicitly requested
// read-only (sql --readonly) so the driver may override an AUTOMATIC
// access_mode.
//
// slqArgs are the args of an SLQ query, and are nil for a SQL query. Without
// --src, they decide which source --src.schema applies to: see
// slqSchemaTarget.
func determineSources(ctx context.Context, ru *run.Run, requireActive bool, mode driver.AccessMode,
	slqArgs []string,
) error {
	cmd, coll := ru.Cmd, ru.Config.Collection
	activeSrc, err := activeSrcFromFlagsOrConfig(ru)
	if err != nil {
		return err
	}
	// Note: ^ activeSrc could still be nil

	// When --src names the source, @stdin can't become the active source, so
	// apply --src.schema now, before reading stdin: a bad schema fails fast.
	srcFlagSet := cmdFlagChanged(cmd, flag.ActiveSrc)
	if srcFlagSet {
		if err = applyFlagActiveSchema(ctx, ru, activeSrc, mode); err != nil {
			return err
		}
	}

	// check if there's input on stdin
	stdinSrc, err := checkStdinSource(ctx, ru)
	if err != nil {
		return err
	}

	if stdinSrc != nil {
		// We have a valid source on stdin.

		// Add the stdin source to coll.
		err = coll.Add(stdinSrc)
		if err != nil {
			return err
		}

		if !srcFlagSet {
			// If the user has not explicitly set an active
			// source via flag, then we set the stdin pipe data
			// source as the active source.
			// We do this because the @stdin src is commonly the
			// only data source the user cares about in a pipe
			// situation.
			_, err = coll.SetActive(stdinSrc.Handle, false)
			if err != nil {
				return err
			}
			activeSrc = stdinSrc
		}
	}

	if activeSrc == nil && requireActive {
		return errz.New(msgNoActiveSrc)
	}

	if !srcFlagSet && cmdFlagChanged(cmd, flag.ActiveSchema) {
		// Without --src, apply --src.schema only after stdin detection, so
		// that it applies to the source the query reads: the active source,
		// which may just have become @stdin, or the source the query names.
		target := activeSrc
		if slqArgs != nil {
			var ok bool
			if target, ok, err = slqSchemaTarget(ctx, ru, slqArgs, activeSrc); err != nil {
				return err
			}
			if !ok {
				return nil
			}
		}

		if err = applyFlagActiveSchema(ctx, ru, target, mode); err != nil {
			return err
		}
	}

	return nil
}

// slqSchemaTarget returns the source that --src.schema applies to for the SLQ
// query in args, given the active source, which may be nil. See
// querySources.schemaTarget.
//
// If the query is certain to fail for a reason other than the flag, such as a
// syntax error, an unknown source, or no source to read a table from, ok is
// false and the flag isn't applied. The command's own checks then report the
// failure, in the same order as without the flag. It's called after stdin
// detection, so @stdin is in the collection.
func slqSchemaTarget(ctx context.Context, ru *run.Run, args []string, active *source.Source,
) (target *source.Source, ok bool, err error) {
	slq, err := buildSLQ(args)
	if err != nil {
		return nil, false, nil //nolint:nilerr // The command reports it.
	}
	qs, err := newQuerySources(slq)
	if err != nil || qs.joinWithoutTable {
		return nil, false, nil //nolint:nilerr // The command reports it.
	}
	if err = libsq.CheckSLQ(ctx, run.NewQueryContext(ru, nil), slq); err != nil {
		return nil, false, nil //nolint:nilerr // The command reports it.
	}
	if active == nil && qs.activeTable {
		// The query reads a table from the active source, and there is none.
		return nil, false, nil
	}

	if target, err = qs.schemaTarget(ru.Config.Collection, active); err != nil {
		return nil, false, err
	}
	return target, true, nil
}

// querySources describes the sources that an SLQ query reads. It decides
// which source --src.schema applies to when --src isn't given.
type querySources struct {
	// reads are the handles of the sources the query reads, sorted and
	// deduplicated. An empty handle denotes the active source.
	reads []string

	// joinWithoutTable is true if the query has a join but no table selector
	// before it. The pipeline rejects such a query.
	joinWithoutTable bool

	// activeTable is true if the query's leftmost table has no handle, or
	// the @active handle, and so needs an active source. It's false if the
	// table names the active source by its own handle.
	activeTable bool
}

// newQuerySources parses the SLQ query slq, and returns its querySources. It
// resolves sources as the query pipeline does: the query's base source is its
// leftmost table's source, or, for a query without a table, its first handle;
// either may be the active source. A join table without a handle belongs to
// the base source.
func newQuerySources(slq string) (*querySources, error) {
	a, err := ast.Parse(nil, slq)
	if err != nil {
		return nil, err
	}

	insp := ast.NewInspector(a)
	joins, err := insp.FindJoins()
	if err != nil {
		return nil, err
	}

	qs := &querySources{}
	left := insp.FindFirstTableSelector()
	if left == nil {
		qs.reads = []string{normalizeActiveHandle(insp.FindFirstHandle())}
		qs.joinWithoutTable = len(joins) > 0
		return qs, nil
	}

	qs.activeTable = normalizeActiveHandle(left.Handle()) == ""
	reads := []string{left.Handle()}
	for _, join := range joins {
		if h := join.Table().Handle(); h != "" {
			reads = append(reads, h)
		}
	}

	for i := range reads {
		reads[i] = normalizeActiveHandle(reads[i])
	}
	slices.Sort(reads)
	qs.reads = slices.Compact(reads)
	return qs, nil
}

// normalizeActiveHandle returns "", which denotes the active source, if handle
// is the reserved [source.ActiveHandle], and otherwise returns handle.
func normalizeActiveHandle(handle string) string {
	if handle == source.ActiveHandle {
		return ""
	}
	return handle
}

// schemaTarget returns the source that --src.schema applies to, given the
// active source, which may be nil. That's the active source if the query
// reads it, and otherwise the one source that the query reads. If the query
// reads more than one source, and not the active source, the flag is
// ambiguous, and an error is returned.
func (qs *querySources) schemaTarget(coll *source.Collection, active *source.Source) (*source.Source, error) {
	others := make([]*source.Source, 0, len(qs.reads))
	for _, h := range qs.reads {
		if h == "" || (active != nil && h == active.Handle) {
			return active, nil
		}

		src, err := coll.Get(h)
		if err != nil {
			return nil, err
		}
		others = append(others, src)
	}

	if len(others) == 1 {
		return others[0], nil
	}

	return nil, errz.Errorf("--%s is ambiguous: the query reads %s",
		flag.ActiveSchema, joinAnd(qs.reads))
}

// joinAnd joins items as a list in prose: "a and b", or "a, b, and c".
func joinAnd(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	default:
		return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
	}
}

// applyFlagActiveSchema applies [flag.ActiveSchema], if set, to src, and
// verifies that the resulting catalog and schema exist. It is a no-op if the
// flag isn't set.
//
// See also: processFlagActiveSchema, verifySourceCatalogSchema.
func applyFlagActiveSchema(ctx context.Context, ru *run.Run, src *source.Source, mode driver.AccessMode) error {
	srcModified, err := processFlagActiveSchema(ru.Cmd, src)
	if err != nil {
		return err
	}

	if srcModified {
		return verifySourceCatalogSchema(ctx, ru, src, mode)
	}

	return nil
}

// activeSrcFromFlagsOrConfig gets the active source, either
// from [flag.ActiveSrc] or from srcs.Active. An error is returned
// if the flag src is not found: if the flag src is found,
// it is set as the active src on coll. If the flag was not
// set and there is no active src in coll, (nil, nil) is
// returned.
//
// It doesn't apply [flag.ActiveSchema]: determineSources does that once it
// knows whether @stdin is the active source.
func activeSrcFromFlagsOrConfig(ru *run.Run) (*source.Source, error) {
	cmd, coll := ru.Cmd, ru.Config.Collection
	var activeSrc *source.Source

	if cmdFlagChanged(cmd, flag.ActiveSrc) {
		// The user explicitly wants to set an active source
		// just for this query.

		handle, _ := cmd.Flags().GetString(flag.ActiveSrc)
		s, err := coll.Get(handle)
		if err != nil {
			return nil, errz.Wrapf(err, "flag --%s", flag.ActiveSrc)
		}

		activeSrc, err = coll.SetActive(s.Handle, false)
		if err != nil {
			return nil, err
		}
	} else {
		activeSrc = coll.Active()
	}

	return activeSrc, nil
}

// verifySourceCatalogSchema verifies that src's non-empty [source.Source.Catalog]
// and [source.Source.Schema] are valid, in that they are referenceable in src's
// DB. If both fields are empty, this is a no-op. This function is typically
// used when the source's catalog or schema are modified, e.g. via [flag.ActiveSchema].
//
// The catalog is checked only if src's driver has Dialect().Catalog. On any
// other driver (SQLite, rqlite, MySQL, Oracle, etc.) SLQ ignores the catalog
// (see [driver.DefaultQualifyTable]), so a catalog from the source's config
// has no effect, and must not make a valid --src.schema fail. The check is
// skipped there, not rejected: if only the catalog is set, there is nothing
// to verify, and the source isn't opened.
//
// The validation grip is opened read-only (via the mode argument, which
// every caller passes as a read-only mode) and is NOT cached in
// [driver.Grips]: schema/catalog existence checks are pure reads, and
// caching here would have surprising downstream effects. In particular,
// for DuckDB with a `--readonly --insert` invocation, a cached RW grip
// from validation would silently defeat the source-side read-only intent
// (and a cached RO grip would defeat the destination-side RW intent on a
// self-insert). Keeping this open ephemeral and read-only sidesteps both
// pitfalls.
//
// See also: processFlagActiveSchema.
func verifySourceCatalogSchema(ctx context.Context, ru *run.Run, src *source.Source, mode driver.AccessMode) error {
	if src.Catalog == "" && src.Schema == "" {
		return nil
	}

	d, err := ru.Grips.DriverFor(src.Type())
	if err != nil {
		return err
	}
	sqlDrvr, ok := d.(driver.SQLDriver)
	if !ok {
		return errz.Errorf("%s: driver %s does not support catalog/schema validation",
			src.Handle, src.Type())
	}

	checkCatalog := src.Catalog != "" && sqlDrvr.Dialect().Catalog
	if !checkCatalog && src.Schema == "" {
		return nil
	}

	// This validation open is always read-only (a pure catalog/schema
	// existence check). mode is passed by the caller: ModeReadOnly for
	// the implicit case, or ModeReadOnlyExplicit when the user requested
	// read-only (sql --readonly) so the driver may override an AUTOMATIC
	// access_mode. The driver may still open READ_WRITE if the source URL
	// pins access_mode (user URL always wins).

	// Bypassing Grips also bypasses the ${scheme:path} placeholder
	// resolution that Grips.doOpen performs, so resolve here before
	// handing src to the driver.
	openSrc, err := driver.ResolveSourceSecrets(ctx, ru.SecretRegistry, src)
	if err != nil {
		return err
	}

	// Likewise for the base config options, which Grips.Open merges.
	openSrc = driver.SourceWithBaseOptions(openSrc, ru.Config.Options)

	grip, err := d.Open(ctx, openSrc, mode)
	if err != nil {
		return err
	}
	defer lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseDB, grip)

	db, err := grip.DB(ctx)
	if err != nil {
		return err
	}

	var exists bool
	if checkCatalog {
		if exists, err = sqlDrvr.CatalogExists(ctx, db, src.Catalog); err != nil {
			return err
		}
		if !exists {
			return errz.Errorf("%s: catalog {%s} doesn't exist or not referenceable", src.Handle, src.Catalog)
		}
	}

	if src.Schema != "" {
		if exists, err = sqlDrvr.SchemaExists(ctx, db, src.Schema); err != nil {
			return err
		}
		if !exists {
			return errz.Errorf("%s: schema {%s} doesn't exist or not referenceable", src.Handle, src.Schema)
		}
	}

	return nil
}

// getCmdSource gets the source specified in args[0], or if args is empty, the
// active source, and calls applySourceOptions. If [flag.ActiveSchema] is set,
// the [source.Source.Catalog] and [source.Source.Schema] fields are configured
// (and validated) as appropriate.
//
// See: applySourceOptions, processFlagActiveSchema, verifySourceCatalogSchema.
func getCmdSource(cmd *cobra.Command, args []string, mode driver.AccessMode) (*source.Source, error) {
	ru := run.FromContext(cmd.Context())

	var src *source.Source
	var err error
	if len(args) == 0 {
		if src = ru.Config.Collection.Active(); src == nil {
			return nil, errz.New("no active source")
		}
	} else {
		src, err = ru.Config.Collection.Get(args[0])
		if err != nil {
			return nil, err
		}
	}

	if !cmdFlagChanged(cmd, flag.ActiveSchema) {
		return src, nil
	}

	// Handle flag.ActiveSchema (--src.schema=CATALOG.SCHEMA). This func may
	// mutate src's Catalog and Schema fields if appropriate.
	var srcModified bool
	if srcModified, err = processFlagActiveSchema(cmd, src); err != nil {
		return nil, err
	}

	if err = applySourceOptions(cmd, src); err != nil {
		return nil, err
	}

	if srcModified {
		if err = verifySourceCatalogSchema(cmd.Context(), ru, src, mode); err != nil {
			return nil, err
		}
	}

	return src, nil
}

func parseActiveSchemaFlag(cmd *cobra.Command) (catalog, schema string, err error) {
	val, _ := cmd.Flags().GetString(flag.ActiveSchema)
	if val = strings.TrimSpace(val); val == "" {
		return "", "", errz.Errorf("active catalog/schema specified via --%s, but schema is empty",
			flag.ActiveSchema)
	}

	catalog, schema, err = ast.ParseCatalogSchema(val)
	if err != nil {
		if shown := source.RedactArg(val); shown != val {
			return "", "", errz.Errorf("invalid active schema specified via --%s: %q: must be a name, not a location",
				flag.ActiveSchema, shown)
		}
		return "", "", errz.Wrapf(err, "invalid active schema specified via --%s",
			flag.ActiveSchema)
	}

	return catalog, schema, nil
}

// processFlagActiveSchema processes the --src.schema flag, setting appropriate
// [source.Source.Catalog] and [source.Source.Schema] values on src, the source
// the flag applies to. If src is modified by this function, modified returns
// true. If [flag.ActiveSchema] is not set, this is no-op. If src is nil, an
// error is returned.
//
// See also: verifySourceCatalogSchema.
func processFlagActiveSchema(cmd *cobra.Command, src *source.Source) (modified bool, err error) {
	ru := run.FromContext(cmd.Context())
	if !cmdFlagChanged(cmd, flag.ActiveSchema) {
		// Nothing to do here
		return false, nil
	}
	if src == nil {
		return false, errz.Errorf("active catalog/schema specified via --%s, but active source is nil",
			flag.ActiveSchema)
	}

	// A document source (CSV, JSON, Excel, etc.) has no schemas of its own.
	// The internal database it is ingested into is an implementation detail,
	// so --src.schema doesn't apply to it, whatever its value.
	d, err := ru.DriverRegistry.DriverFor(src.Type())
	if err != nil {
		return false, err
	}
	drvr, ok := d.(driver.SQLDriver)
	if !ok {
		return false, errz.Errorf("%s: driver {%s} does not support --%s",
			src.Handle, src.Type(), flag.ActiveSchema)
	}

	catalog, schema, err := parseActiveSchemaFlag(cmd)
	if err != nil {
		return false, err
	}

	if catalog != src.Catalog || schema != src.Schema {
		modified = true
	}

	if catalog != "" {
		if !drvr.Dialect().Catalog {
			return false, errz.Errorf("driver {%s} does not support catalog", src.Type())
		}

		src.Catalog = catalog
	}

	if schema != "" {
		src.Schema = schema
	}

	return modified, nil
}

// readsStdin reports whether the driver of type typ can read piped input:
// a document driver, or SQLite or DuckDB, whose database file checkStdinSource
// copies to a temp file, as it does a Parquet file. A client/server driver reads
// from a server, not from stdin: with --ingest.driver postgres, piped input
// failed with an unrelated driver error, such as "invalid PostgreSQL
// connection string" (#1709).
func readsStdin(reg *driver.Registry, typ drivertype.Type) bool {
	if typ == drivertype.SQLite || typ == drivertype.DuckDB {
		return true
	}
	drvr, err := reg.DriverFor(typ)
	if err != nil {
		return false
	}
	return !drvr.DriverMetadata().IsSQL
}

// checkStdinSource checks if there's stdin data (on pipe/redirect). If there
// is, that pipe is inspected, and if it has recognizable input, a new source
// instance with handle @stdin is constructed and returned. If stdin is neither
// a pipe nor a redirect of a non-empty file (see stdinHasInput), then
// (nil,nil) is returned, as it is if stdin is a SQL script. An empty pipe is
// read, and fails type detection.
//
// There's special handling for a SQLite db on stdin: the input is copied to
// a temp file, and a Source returned with handle @stdin, but with the location
// set to the temp file path.
func checkStdinSource(ctx context.Context, ru *run.Run) (*source.Source, error) {
	if stdinIsScript(ru.Cmd) {
		return nil, nil //nolint:nilnil
	}

	f := ru.Stdin
	fi, err := f.Stat()
	if err != nil {
		return nil, errz.Wrap(err, "failed to get stat on stdin")
	}

	mode := fi.Mode()
	log := lg.FromContext(ctx).With(lga.File, fi.Name(), lga.Size, fi.Size(), "mode", mode.String())
	switch {
	case !stdinHasInput(fi):
		log.Info("No stdin data detected")
		return nil, nil //nolint:nilnil
	case os.ModeNamedPipe&mode > 0:
		log.Info("Detected stdin pipe via os.ModeNamedPipe")
	default:
		log.Info("Detected stdin redirect via size > 0")
	}

	// If we got this far, we have input from pipe or redirect.

	typ := drivertype.None
	if ru.Cmd.Flags().Changed(flag.IngestDriver) {
		val, _ := ru.Cmd.Flags().GetString(flag.IngestDriver)
		typ = drivertype.Type(val)
		if ru.DriverRegistry.ProviderFor(typ) == nil {
			return nil, errz.Errorf("unknown driver type: %s", typ)
		}
		if !readsStdin(ru.DriverRegistry, typ) {
			return nil, errz.Errorf("--%s: driver {%s} can't read piped input", flag.IngestDriver, typ)
		}
	}

	if err = ru.Files.AddStdin(ctx, f); err != nil {
		return nil, err
	}

	if typ == drivertype.None {
		if typ, err = ru.Files.DetectStdinType(ctx); err != nil {
			return nil, err
		}
		if typ == drivertype.None {
			return nil, errz.New("unable to detect type of stdin")
		}
	}

	if typ != drivertype.SQLite && typ != drivertype.DuckDB && typ != drivertype.Parquet {
		return newSource(
			ctx,
			ru.DriverRegistry,
			typ,
			source.StdinHandle,
			source.StdinHandle,
			options.Options{},
		)
	}

	// We have special handling to allow reading a sqlite or duckdb db, or a
	// parquet file, from stdin, e.g.:
	//
	//  $ cat sakila.db | sq '.actor'
	//  $ cat sakila.duckdb | sq '.actor'
	//  $ cat actor.parquet | sq '.data'
	//
	// DuckDB reads a parquet file in place, so it needs the path of one.
	//
	// We create a temp file, and copy the stdin data to it from the reader
	// returned from Files.NewReader for @stdin. Note that it's too late to copy
	// from stdin directly, because we've already sampled stdin above to determine
	// the driver type. Then we return a source with handle @stdin, but with the
	// location set to the temp file.
	pattern := "stdin_*.db"
	if typ == drivertype.Parquet {
		pattern = "stdin_*.parquet"
	}
	tmpFile, err := ru.Files.CreateTemp(pattern, true)
	if err != nil {
		return nil, err
	}
	defer lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseFileReader, tmpFile)

	src := &source.Source{
		Handle: source.StdinHandle,
		// Location has to be @stdin initially for Files.NewReader to work.
		// We set Location to the temp file path below.
		Location: location.Parse(typ, source.StdinHandle),
	}

	r, err := ru.Files.NewReader(ctx, src, true)
	if err != nil {
		return nil, err
	}

	bar := progress.FromContext(ctx).NewFilesizeCounter("Reading @stdin", tmpFile, "")
	_, err = io.Copy(tmpFile, r)
	bar.Stop()
	if err != nil {
		return nil, err
	}
	if err = errz.Append(tmpFile.Close(), r.Close()); err != nil {
		return nil, err
	}

	scheme := "sqlite3://"
	switch typ { //nolint:exhaustive
	case drivertype.DuckDB:
		scheme = "duckdb://"
	case drivertype.Parquet:
		scheme = ""
	}
	// The path isn't a template, even if it looks like it has a placeholder.
	src.Location = location.ParseLiteral(src.Type(), scheme+tmpFile.Name())
	return src, nil
}

// newSource creates a new Source instance where the
// driver type is known. Opts may be nil.
func newSource(ctx context.Context, dp driver.Provider, typ drivertype.Type, handle, loc string,
	opts options.Options,
) (*source.Source, error) {
	log := lg.FromContext(ctx)

	// loc isn't validated yet, and may carry credentials under a key that
	// location.Loc.Display doesn't recognize: log only its scheme (gh1561).
	if opts == nil {
		log.Debug(
			"Create new data source",
			lga.Handle, handle,
			lga.Driver, typ,
			lga.Scheme, location.Scheme(loc),
		)
	} else {
		log.Debug(
			"Create new data source with opts",
			lga.Handle, handle,
			lga.Driver, typ,
			lga.Scheme, location.Scheme(loc),
		)
	}

	err := source.ValidHandle(handle)
	if err != nil {
		return nil, err
	}

	drvr, err := dp.DriverFor(typ)
	if err != nil {
		return nil, err
	}

	src := &source.Source{Handle: handle, Location: location.Parse(typ, loc), Options: opts}

	canonicalSrc, err := drvr.ValidateSource(src)
	if err != nil {
		return nil, err
	}
	return canonicalSrc, nil
}
