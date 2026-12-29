package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/drivers/bigquery"
	"github.com/neilotoole/sq/drivers/cassandra"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/keyring"
	"github.com/neilotoole/sq/libsq/core/termz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// srcAddExample is the Example text for "sq add". It lives outside
// newSrcAddCmd to keep that function within the funlen limit.
const srcAddExample = `
When adding a data source, LOCATION is the only required arg.

  $ sq add ./actor.csv
  @actor  csv  actor.csv

Note that sq generated the handle "@actor". But you can explicitly specify
a handle.

  # Add a postgres source with handle "@sakila/pg"
  $ sq add --handle @sakila/pg postgres://user:pass@localhost/sakila

This handle format "@sakila/pg" includes a group, "sakila". Using a group
is entirely optional: it is a way to organize sources. For example:

  $ sq add --handle @dev/pg postgres://user:pass@dev.db.acme.com/sakila
  $ sq add --handle @prod/pg postgres://user:pass@prod.db.acme.com/sakila

The format of LOCATION is driver-specific, but is generally a DB connection
string, a file path, or a URL.

  DRIVER://USER:PASS@HOST:PORT/DBNAME?PARAM=VAL
  /path/to/local/file.ext
  https://sq.io/data/test1.xlsx

If LOCATION contains special shell characters, it's necessary to enclose
it in single quotes, or to escape the special character. For example,
note the "\?" in the unquoted location below.

  $ sq add postgres://user:pass@localhost/sakila\?sslmode=disable

A significant advantage of not quoting LOCATION is that sq provides extensive
shell completion when inputting the location value.

If you omit --handle, sq normally generates a handle from LOCATION
and the source driver type. If the handle could include part of a
URL password, sq uses a generic handle such as @source or @source2.
If logging is enabled, sq also logs a warning. Logging is off by
default. Use --handle to choose your own handle.

It's a security hazard to expose the data source password via
the LOCATION string. If flag --password (-p) is set, sq prompt the
user for the password:

  $ sq add postgres://user@localhost/sakila -p
  Password: ****

However, if there's input on stdin, sq will read the password from
there instead of prompting the user:

  # Add a source, but read password from an environment variable
  $ export PASSWD='open:;"_Ses@me'
  $ sq add postgres://user@localhost/sakila -p <<< $PASSWD

  # Same as above, but instead read password from file
  $ echo 'open:;"_Ses@me' > password.txt
  $ sq add postgres://user@localhost/sakila -p < password.txt

There are various driver-specific options available. For example:

  $ sq add actor.csv --ingest.header=false --driver.csv.delim=colon

If flag --driver is omitted, sq will attempt to determine the
type from LOCATION via file suffix, content type, etc. If the result
is ambiguous, explicitly specify the driver type.

  $ sq add --driver=tsv ./mystery.data

Available source driver types can be listed via "sq driver ls". At a
minimum, the following drivers are bundled:

  sqlite3    SQLite
  rqlite     rqlite
  duckdb     DuckDB
  postgres   PostgreSQL
  sqlserver  Microsoft SQL Server
  mysql      MySQL
  clickhouse ClickHouse
  oracle     Oracle Database (experimental)
  databricks Databricks (beta)
  bigquery   Google BigQuery (beta)
  cassandra  Apache Cassandra (beta)
  csv        Comma-Separated Values
  tsv        Tab-Separated Values
  json       JSON
  jsona      JSON Array: LF-delimited JSON arrays
  jsonl      JSON Lines: LF-delimited JSON objects
  xlsx       Microsoft Excel XLSX

DRIVER NOTES:

The clickhouse driver will automatically apply a default port if not
specified: 9000 for non-secure, or 9440 for secure (when "secure=true"
is in the connection string). This differs from the underlying clickhouse-go
library, which does not apply a default port.

The databricks driver also accepts a Databricks Go driver DSN, with or
without "https://", and a JDBC URL ("jdbc:databricks://" or "jdbc:spark://")
with AuthMech=3 or no AuthMech. sq add stores each in "databricks://" form.
With flag -p, sq prompts for the personal access token.

A bigquery location is a project and a dataset. BigQuery has no user or
password. Instead, sq logs in with Google's application-default credentials,
which "gcloud auth application-default login" sets up, or with the credentials
file, such as a service account key, that parameter "credentials_file" names.
Queries are billed to the location's project, unless parameter
"billing_project" names another. By default, BigQuery refuses a query that
would bill more than 10 GiB: see --driver.bigquery.max-bytes-billed.

If there isn't already an active source, the newly added source becomes the
active source (but the active group does not change). Otherwise you can
use flag --active to make the new source active.

More examples:

  # Add a source, but prompt user for password
  $ sq add postgres://user@localhost/sakila -p
  Password: ****

  # Explicitly set flags
  $ sq add --handle @sakila_pg --driver postgres postgres://user:pass@localhost/sakila

  # Same as above, but with short flags
  $ sq add -n @sakila_pg -d postgres postgres://user:pass@localhost/sakila

  # Specify some params (note escaped chars)
  $ sq add postgres://user:pass@localhost/sakila\?sslmode=disable\&application_name=sq

  # Specify some params, but use quoted string (no shell completion)
  $ sq add 'postgres://user:pass@localhost/sakila?sslmode=disable&application_name=sq''

  # Add a SQL Server source; will have generated handle @sakila
  $ sq add 'sqlserver://user:pass@localhost?database=sakila'

  # Add an Oracle source (experimental)
  $ sq add 'oracle://user:pass@localhost:1521/ORCLPDB1'

  # Add a SQL warehouse on Databricks (beta), prompting for the token
  $ sq add 'databricks://dbc-xxxxxxxx-xxxx.cloud.databricks.com:443/sql/1.0/warehouses/abcdef1234567890?catalog=main' -p

  # Add a BigQuery dataset (beta), using your gcloud login
  $ sq add 'bigquery://my-project/sakila'

  # Add a public BigQuery dataset, billing queries to your own project
  $ sq add 'bigquery://bigquery-public-data/usa_names?billing_project=my-project'

  # Add a BigQuery dataset, using a service account key
  $ sq add 'bigquery://my-project/sakila?credentials_file=~/key.json'

  # Add a Cassandra source, with two hosts and the keyspace "sakila"
  $ sq add 'cassandra://user@node1,node2:9042/sakila' -p

  # Add a SQLite DB, and immediately make it the active source
  $ sq add ./testdata/sqlite1.db --active

  # Add an Excel spreadsheet, with options
  $ sq add ./testdata/test1.xlsx --ingest.header=true

  # Add a CSV source, with options
  $ sq add ./testdata/person.csv --ingest.header=true

  # Add a CSV source from a URL (will be downloaded)
  $ sq add https://sq.io/testdata/actor.csv

  # Add a source, and make it the active source (and group)
  $ sq add ./actor.csv --handle @csv/actor

  # Add a currently unreachable source
  $ sq add postgres://user:pass@db.offline.com/sakila --skip-verify`

func newSrcAddCmd(registry commandRegistry) *cobra.Command {
	cmd := &cobra.Command{
		Use:               "add [--handle @HANDLE] LOCATION",
		RunE:              execSrcAdd,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeAddLocation,
		Example:           srcAddExample,
		Short:             "Add data source",
		Long:              `Add data source specified by LOCATION, optionally identified by @HANDLE.`,
	}

	addTextFormatFlags(cmd)
	cmd.Flags().BoolP(flag.JSON, flag.JSONShort, false, flag.JSONUsage)
	addOptionFlag(cmd.Flags(), OptCompact)
	cmd.Flags().BoolP(flag.YAML, flag.YAMLShort, false, flag.YAMLUsage)

	cmd.Flags().StringP(flag.AddDriver, flag.AddDriverShort, "", flag.AddDriverUsage)
	panicOn(cmd.RegisterFlagCompletionFunc(flag.AddDriver, completeDriverType))

	cmd.Flags().StringP(flag.Handle, flag.HandleShort, "", flag.HandleUsage)
	cmd.Flags().BoolP(flag.PasswordPrompt, flag.PasswordPromptShort, false, flag.PasswordPromptUsage)
	cmd.Flags().String(flag.AddStore, "", flag.AddStoreUsage)
	panicOn(cmd.Flags().SetAnnotation(flag.AddStore, annotationConfigKey, []string{secret.OptSecretsStore.Key()}))
	setFlagSupportedValues(cmd, flag.AddStore, flag.AddStoreInline, flag.AddStoreKeyring)
	cmd.Flags().Bool(flag.SkipVerify, false, flag.SkipVerifyUsage)
	cmd.Flags().BoolP(flag.AddActive, flag.AddActiveShort, false, flag.AddActiveUsage)

	addOptionFlag(cmd.Flags(), driver.OptIngestHeader)
	addOptionFlag(cmd.Flags(), csv.OptEmptyAsNull)
	addOptionFlag(cmd.Flags(), csv.OptTextColumns)
	addOptionFlag(cmd.Flags(), csv.OptDelim)
	panicOn(cmd.RegisterFlagCompletionFunc(csv.OptDelim.Flag().Name, completeStrings(csv.NamedDelims()...)))
	addOptionFlag(cmd.Flags(), databricks.OptAnsiMode)
	addOptionFlag(cmd.Flags(), bigquery.OptMaxBytesBilled)
	addOptionFlag(cmd.Flags(), cassandra.OptAllowFullScan)

	registry.add(cmd, addContracts, func(cmd *cobra.Command, args []string) (string, error) {
		return "", validateAddArgs(cmd, args)
	})
	return cmd
}

// validateAddArgs checks --jsonschema requests. Inspect only the supplied
// arguments here, before probing files, inferring drivers or reading secrets.
func validateAddArgs(cmd *cobra.Command, args []string) error {
	if cmdFlagChanged(cmd, flag.Handle) {
		handle, _ := cmd.Flags().GetString(flag.Handle)
		if err := source.ValidNewHandle(handle); err != nil {
			return err
		}
	}
	loc := wrapBareSecretURI(strings.TrimSpace(args[0]))
	if loc == "" {
		return errz.New("empty source location")
	}
	if _, err := hasLocationPlaceholder(loc); err != nil {
		return err
	}
	loc, err := classifyDatabricksForAdd(cmd, loc, false)
	if err != nil {
		return err
	}
	if _, err = checkAddPlaceholder(cmd, loc); err != nil {
		return err
	}
	if !cmdFlagChanged(cmd, flag.AddStore) {
		return nil
	}
	store, err := resolveSecretStore(cmd, nil)
	if err != nil {
		return err
	}
	if store == flag.AddStoreKeyring {
		typ := driverFlagType(cmd)
		if typ == drivertype.None && location.IsSQL(loc) {
			typ = drivertype.Type(location.Scheme(loc))
		}
		return validateKeyringLocation(location.Parse(typ, loc), cmdFlagIsSetTrue(cmd, flag.PasswordPrompt))
	}
	return nil
}

// checkAddPlaceholder returns true if loc has a placeholder. That points at an
// external store, so it's an error to use it with a flag that only applies when
// sq owns the secret: --store, or --password.
func checkAddPlaceholder(cmd *cobra.Command, loc string) (bool, error) {
	hasPlaceholder, err := hasLocationPlaceholder(loc)
	if err != nil {
		return false, err
	}
	if !hasPlaceholder {
		return false, nil
	}
	var name string
	switch {
	case cmdFlagChanged(cmd, flag.AddStore):
		name = flag.AddStore
	case cmdFlagIsSetTrue(cmd, flag.PasswordPrompt):
		name = flag.PasswordPrompt
	default:
		return true, nil
	}
	return false, errz.Errorf("--%s is not supported when the location has a ${...} placeholder", name)
}

func execSrcAdd(cmd *cobra.Command, args []string) (err error) {
	ctx := cmd.Context()
	ru := run.FromContext(ctx)

	// The config lock is taken only to save the source (see saveAddedSource)
	// and to ping a DuckDB source (see pingAddedSource), because the other
	// steps can wait on the user or the network. Until the source is saved,
	// ru.Config is config as loaded at startup, and checks against it only
	// serve to fail early.

	// keyringRollbackID is set non-empty by applyPassword when (and only
	// when) --store keyring mints a fresh keyring entry. If anything in
	// this function later returns an error before the config is
	// persisted, the deferred cleanup deletes that orphan. After
	// ConfigStore.Save succeeds, the placeholder is committed to YAML
	// and we MUST NOT delete the entry — doing so would leave a
	// dangling reference. The id is cleared at that point.
	var keyringRollbackID string
	defer func() {
		if err != nil && keyringRollbackID != "" {
			if delErr := keyring.NewStore().Delete(ctx, keyringRollbackID); delErr != nil {
				// Rollback failed: the user may have an orphan keyring
				// entry they can't easily find (orphan-listing is
				// pending — see #715). Log so the failure is at least
				// recoverable from debug output.
				lg.FromContext(ctx).Warn("Failed to roll back keyring entry on sq add error",
					lga.Path, keyringRollbackID, lga.Err, delErr)
			}
		}
	}()

	loc := wrapBareSecretURI(strings.TrimSpace(args[0]))
	// Check placeholder syntax on the location as typed. The Databricks
	// classifier treats a location with a malformed placeholder as literal
	// text and percent-encodes it, which hides the syntax error.
	if _, err = hasLocationPlaceholder(loc); err != nil {
		return err
	}
	// The Databricks classifier runs before location.Abs, which would
	// otherwise turn a scheme-less DSN into a file path.
	if loc, err = classifyDatabricksForAdd(cmd, loc, true); err != nil {
		return err
	}
	if !location.IsServer(driverFlagType(cmd)) {
		// A server's connection string, such as "host=db user=alice", isn't a path.
		loc = location.Abs(loc)
	}
	typedLoc := loc
	handle, err := handleForAdd(cmd, ru.Config.Collection, loc)
	if err != nil {
		return err
	}

	if ru.Config.Collection.IsExistingSource(handle) {
		return errz.Errorf("source handle already exists: %s", handle)
	}

	if err = ru.Config.Collection.ValidNewHandle(handle); err != nil {
		return err
	}

	hasPlaceholder, err := checkAddPlaceholder(cmd, loc)
	if err != nil {
		return err
	}
	if hasPlaceholder {
		// Resolve relative ${file:...} paths against the current working
		// directory. The file resolver itself only accepts absolute paths
		// (or ~/...) — but at add time we know where the user is and can
		// capture that intent before persisting the placeholder. Other
		// schemes pass through unchanged.
		if loc, err = secret.RewritePlaceholders(ctx, loc, absolutizeFilePath); err != nil {
			return err
		}
	}

	if err = checkFileLocationEscape(loc, hasPlaceholder); err != nil {
		return err
	}

	typ, err := resolveDriverType(ctx, ru, cmd, handle, loc, hasPlaceholder)
	if err != nil {
		return err
	}

	if ru.DriverRegistry.ProviderFor(typ) == nil {
		return errz.Errorf("unsupported driver type {%s}", typ)
	}

	// Check the option flags as soon as the driver type is known, so that an
	// option of another driver fails before any password prompt or keyring
	// write. See #2103.
	o, err := getSrcOptionsFromFlags(cmd.Flags(), ru.OptionsRegistry, typ, handle)
	if err != nil {
		return err
	}

	// File-path munging and password application only make sense for
	// non-placeholder Locations. A placeholder is opaque to sq at this
	// stage: nothing to munge, no inline password to relocate.
	if !hasPlaceholder {
		if loc, err = mungeLocationForType(ctx, typ, loc); err != nil {
			return err
		}
		// ValidateSource's error can quote part of loc as it's typed, with "$$" for "$".
		location.ParseLiteral(typ, loc).RegisterSecrets(ru.SecretRegistry.Scrubber(), nil)

		// The pre-detection escape check covers bare file paths; munged
		// file-DB locations (sqlite3:///path, duckdb:///path) carry the
		// '$$' bytes inside a DSN, so check the extracted path here.
		// Especially important for SQLite, which CREATES missing files
		// on open: without this, the ping would silently create and
		// open an empty DB at the interpreted path.
		if fpath, isFileDB := fileDBPath(typ, loc); isFileDB {
			if err = checkPathEscape(fpath); err != nil {
				return err
			}
		}

		// Apply password: store in keyring or inline, per flags and config.
		// keyringRollbackID is set when --store keyring mints a new entry;
		// the deferred cleanup at the top of execSrcAdd undoes it on err.
		if loc, keyringRollbackID, err = applyPassword(ctx, cmd, ru, typ, loc); err != nil {
			return err
		}
	}

	src, err := newSource(
		ctx,
		ru.DriverRegistry,
		typ,
		handle,
		loc,
		o,
	)
	if err != nil {
		return err
	}

	drvr, err := ru.DriverRegistry.DriverFor(src.Type())
	if err != nil {
		return err
	}

	// Detection may rewrite src.Location (e.g. appending ?tls=true
	// for a TLS-only rqlite endpoint), so it runs before the source
	// is added to the collection and before Ping verifies it.
	if err = detectConnParamsForAdd(ctx, cmd, ru.SecretRegistry, drvr, src, ru.Config.Options); err != nil {
		return err
	}

	// Check that src can be added before pinging it, because the ping can
	// create a file. Use a clone: saveAddedSource adds src to the real thing.
	if err = ru.Config.Collection.Clone().Add(src); err != nil {
		return err
	}

	if !cmdFlagIsSetTrue(cmd, flag.SkipVerify) {
		// Typically we want to ping the source before adding it.
		// But, sometimes not, for example if a source is temporarily offline.
		// Resolve secret placeholders first: with --store keyring we just
		// wrote the full DSN to keyring and src.Location holds a
		// ${keyring:...} placeholder; the driver can't ping that literal
		// string. Same expansion is needed for ${env:...}, ${file:...},
		// or any composition form.
		var pingSrc *source.Source
		pingSrc, err = driver.ResolveSourceSecrets(ctx, ru.SecretRegistry, src)
		if err != nil {
			return err
		}
		// The added source must not store the base config options, so they're
		// merged only into the source that's pinged.
		pingSrc = driver.SourceWithBaseOptions(pingSrc, ru.Config.Options)
		// Ping read-write (not read-only like "sq ping"): "sq add" validates
		// the source the way it will be used (writable by default), and for a
		// not-yet-existing file source (DuckDB, SQLite) the read-write ping
		// creates the file, which is the established add-a-new-file behavior.
		// See driver.Driver.Ping.
		if err = pingAddedSource(ctx, ru, drvr, pingSrc); err != nil {
			return err
		}
	}

	if err = saveAddedSource(cmd, src, typedLoc, keyringRollbackID); err != nil {
		return err
	}
	// Placeholder is now persisted to YAML; the keyring entry it
	// references is no longer rollback-eligible — deleting it would
	// leave a dangling ${keyring:<id>} in the saved config.
	keyringRollbackID = ""

	if hasPlaceholder && src.Location.HasSecret() &&
		secret.OptSecretsStore.Get(options.FromContext(ctx)) == flag.AddStoreKeyring {
		_, _ = fmt.Fprintf(ru.ErrOut, "sq: warning: %s: location has both a secret and a placeholder, "+
			"so the secret is saved in sq.yml, not in the keyring\n", src.Handle)
	}

	if src, err = ru.Config.Collection.Get(src.Handle); err != nil {
		return err
	}

	return ru.Writers.Source.Added(ru.Config.Collection, src)
}

// pingAddedSource pings src read-write. Arg src's secrets must already be
// resolved.
//
// Two processes can't have a DuckDB file open read-write at once. So, for
// DuckDB, the config lock is held during the ping, to keep concurrent sq add
// runs for the same file from failing. The ping only opens a local file, so it
// doesn't hold up other commands for long.
func pingAddedSource(ctx context.Context, ru *run.Run, drvr driver.Driver, src *source.Source) error {
	if src.Type() == drivertype.DuckDB {
		lock, err := ru.ConfigStore.Lockfile()
		if err != nil {
			return errz.Wrap(err, "failed to get config lock")
		}
		timeout := config.OptConfigLockTimeout.Get(options.FromContext(ctx))
		unlock, err := newProgressLockFunc(lock, "acquire config lock", timeout)(ctx)
		if err != nil {
			return err
		}
		defer unlock()
	}

	return drvr.Ping(ctx, src, driver.ModeReadWrite)
}

// saveAddedSource adds src to config, under the config lock. If the user
// didn't specify a handle, src's handle is suggested again from typedLoc,
// because another process may have taken the handle, or changed the active
// group, since sq add started.
//
// Arg keyringID is the keyring entry that was created for src, or empty.
func saveAddedSource(cmd *cobra.Command, src *source.Source, typedLoc, keyringID string) error {
	return lockUpdateConfig(cmd, func(cfg *config.Config) error {
		// With both --skip-verify and --driver, sq add never reads an entry that
		// the user refers to, so the entry doesn't need to exist. An entry that
		// sq add created always does.
		neverRead := cmdFlagIsSetTrue(cmd, flag.SkipVerify) && cmdFlagChanged(cmd, flag.AddDriver)
		if keyringID != "" || !neverRead {
			if err := requireKeyringEntries(cmd.Context(), src.Location); err != nil {
				return err
			}
		}

		if !cmdFlagChanged(cmd, flag.Handle) {
			var err error
			if src.Handle, err = suggestHandleForAdd(cfg.Collection, driverForHandle(cmd), typedLoc); err != nil {
				return err
			}
		}

		if cfg.Collection.IsExistingSource(src.Handle) {
			return errz.Errorf("source handle already exists: %s", src.Handle)
		}

		if err := cfg.Collection.ValidNewHandle(src.Handle); err != nil {
			return err
		}

		if err := cfg.Collection.Add(src); err != nil {
			return err
		}

		if cfg.Collection.Active() == nil || cmdFlagIsSetTrue(cmd, flag.AddActive) {
			// If no current active data source, use this one, OR if
			// flagAddActive is true.
			if _, err := cfg.Collection.SetActive(src.Handle, false); err != nil {
				return err
			}

			// However, we do not set the active group to be the new src's group.
			// In UX testing, it led to confused users.
		}
		return nil
	})
}

// requireKeyringEntries returns an error if loc refers to a keyring entry that
// doesn't exist. Until a source that refers to an entry is saved, the entry
// looks like an orphan to "sq config keyring prune", which could have deleted
// it since sq add created or verified it. Call requireKeyringEntries with the
// config lock held: prune takes the lock too, so it can't delete the entry
// between the check and the save.
func requireKeyringEntries(ctx context.Context, loc location.Loc) error {
	refs, err := loc.Refs()
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if ref.Scheme != "keyring" {
			continue
		}
		ok, err := keyring.NewStore().Exists(ctx, ref.Path)
		if err != nil {
			return err
		}
		if !ok {
			return errz.Errorf("keyring entry was deleted before the source was saved: %s", ref.Path)
		}
	}
	return nil
}

// driverForHandle returns the type to suggest a handle for: the value of --driver if it's the
// driver of a server, or else drivertype.None, which leaves it to the location's scheme.
func driverForHandle(cmd *cobra.Command) drivertype.Type {
	if typ := driverFlagType(cmd); location.IsServer(typ) {
		return typ
	}
	return drivertype.None
}

// driverFlagType returns the value of --driver, or drivertype.None if it isn't set.
func driverFlagType(cmd *cobra.Command) drivertype.Type {
	val, _ := cmd.Flags().GetString(flag.AddDriver)
	return drivertype.Type(strings.TrimSpace(val))
}

// handleForAdd honors --handle and warns when the URL needs a generic handle.
func handleForAdd(cmd *cobra.Command, coll *source.Collection, loc string) (string, error) {
	if cmdFlagChanged(cmd, flag.Handle) {
		handle, _ := cmd.Flags().GetString(flag.Handle)
		return handle, nil
	}
	typ := driverForHandle(cmd)
	handle, err := suggestHandleForAdd(coll, typ, loc)
	if err != nil {
		return "", err
	}
	if location.Parse(typ, loc).Ambiguous() {
		lg.FromContext(cmd.Context()).Warn("Using a generic handle: can't tell which part of the location is the password",
			lga.Handle, handle)
	}
	return handle, nil
}

// suggestHandleForAdd returns a handle for loc that isn't used in coll. For typ, see
// driverForHandle.
func suggestHandleForAdd(coll *source.Collection, typ drivertype.Type, loc string) (string, error) {
	handle, err := source.SuggestHandle(coll, typ, loc)
	if err != nil {
		return "", errz.Wrap(err, "unable to suggest a handle: use --handle flag")
	}
	return handle, nil
}

// hasLocationPlaceholder distinguishes a placeholder from an escaped
// literal such as "$${env:X}". A syntax error can quote part of a remote
// URL, including a token in its path or query.
func hasLocationPlaceholder(loc string) (bool, error) {
	refs, err := secret.ExtractRefs(loc)
	if err != nil {
		if location.KindOf(loc) == location.KindHTTP {
			return false, errz.New("parse placeholders in remote location: invalid syntax")
		}
		return false, errz.Wrap(err, "parse placeholders in location")
	}
	return len(refs) > 0, nil
}

// resolveSecretStore returns the secret-storage mode to use for the
// current sq add invocation: either flag.AddStoreInline or
// flag.AddStoreKeyring. The --store flag wins; if absent, the
// secrets.store config option provides the default ("inline" out of
// the box). An invalid --store value yields a clear error.
func resolveSecretStore(cmd *cobra.Command, opts options.Options) (string, error) {
	if cmdFlagChanged(cmd, flag.AddStore) {
		v, _ := cmd.Flags().GetString(flag.AddStore)
		switch v {
		case flag.AddStoreInline, flag.AddStoreKeyring:
			return v, nil
		default:
			return "", errz.Errorf("invalid --%s value %q: must be %q or %q",
				flag.AddStore, v, flag.AddStoreInline, flag.AddStoreKeyring)
		}
	}
	return secret.OptSecretsStore.Get(opts), nil
}

// applyPassword handles secret storage for sq add. It reads any
// prompted or piped password, then either writes the full DSN to the
// OS keyring (replacing src.Location with a bare "${keyring:<id>}"
// placeholder, per Form B) or splices the password inline into loc.
// The mode is determined by the --store flag, falling back to the
// secrets.store config option.
//
// Returns (newLoc, keyringID, err). keyringID is non-empty only when
// the --store keyring path executed and a fresh keyring entry was
// minted; callers must roll it back via keyring.Delete if subsequent
// steps before the config is persisted fail. For the inline path,
// keyringID is "" and there is nothing to clean up.
func applyPassword(ctx context.Context, cmd *cobra.Command, ru *run.Run, typ drivertype.Type, loc string) (
	newLoc, keyringID string, err error,
) {
	var store string
	store, err = resolveSecretStore(cmd, options.FromContext(ctx))
	if err != nil {
		return loc, "", err
	}
	useKeyring := store == flag.AddStoreKeyring
	storeExplicit := cmdFlagChanged(cmd, flag.AddStore)

	// Read password from stdin/prompt if -p was passed.
	var passwd []byte
	if cmdFlagIsSetTrue(cmd, flag.PasswordPrompt) {
		if location.IsServer(typ) && !location.Parse(typ, loc).IsURL() {
			return loc, "", errz.Errorf("--%s requires a URL location", flag.PasswordPrompt)
		}
		if passwd, err = readPassword(ctx, ru); err != nil {
			return loc, "", err
		}
		if typ == drivertype.Databricks {
			// A Databricks location without credentials gets user "token",
			// the user of a personal access token: the password is the
			// token. The completed location is validated afterwards, by
			// ValidateSource, or before storage, by applyKeyring.
			loc = location.DatabricksWithTokenUser(loc)
		}
	}

	// Route to keyring only when there's actually a secret to store —
	// either in the location, or a password supplied via -p,
	// OR when the user explicitly asked for it via --store keyring.
	// Otherwise (config default of keyring + a source with no
	// credentials, e.g. ./data.csv or postgres://alice@db/sakila),
	// fall through to inline. The user's intent is "add this source";
	// the keyring default shouldn't reject passwordless adds.
	if useKeyring && (storeExplicit || len(passwd) > 0 || location.Parse(typ, loc).HasSecret()) {
		return applyKeyring(ctx, ru, typ, loc, passwd)
	}

	if len(passwd) > 0 {
		// Inline path: splice the prompted/piped password into the URL.
		// The password is a literal, but the stored location is a
		// placeholder template in which '$$' means a literal '$', so
		// escape it; the connect path (ResolveSourceSecrets) unescapes.
		// Escape before WithPassword: '$' is never percent-encoded in
		// userinfo, so the '$$' pairs survive URL encoding intact. The
		// keyring path above needs no escaping: keyring slots hold
		// literal values that Registry.Expand splices raw.
		if loc, err = location.WithPassword(loc, secret.Escape(string(passwd))); err != nil {
			return loc, "", err
		}
	}
	return loc, "", nil
}

// mungeLocationForType applies driver-specific location munging for
// the file-based DB types (SQLite, DuckDB) and Databricks; other types
// pass through unchanged. A Databricks location is already canonical
// here (classifyDatabricksForAdd ran first), so it passes through too.
// Only meaningful for non-placeholder locations: a
// placeholder location is opaque at add time, and gets the
// literal-mode munging at connect time via
// driver.ResolveSourceSecrets. The template variant is used here
// because loc is the typed location, a placeholder template: any cwd
// bytes spliced in by path absolutization are escaped, so a cwd
// containing '$' cannot corrupt the stored template (gh #797).
func mungeLocationForType(ctx context.Context, typ drivertype.Type, loc string) (string, error) {
	munged, err := location.MungeTemplateForDriver(typ, loc)
	if err != nil {
		return "", err
	}
	if munged != loc {
		// loc is unvalidated user input: log only the scheme (gh1561).
		lg.FromContext(ctx).Debug("Munged location",
			lga.Driver, typ, lga.Scheme, location.Scheme(munged))
	}
	return munged, nil
}

// checkFileLocationEscape rejects a typed file location whose '$$'
// escaping is almost certainly unintended; see checkPathEscape.
// Placeholder locations and non-file locations (DSNs) pass through;
// driver-prefixed file-DB paths (sqlite3:, duckdb:) are covered
// separately post-munge via fileDBPath.
func checkFileLocationEscape(loc string, hasPlaceholder bool) error {
	if hasPlaceholder || location.KindOf(secret.Unescape(loc)) != location.KindFile {
		return nil
	}
	return checkPathEscape(loc)
}

// checkPathEscape errors when a regular file exists at the typed
// (template) path but not at the template-interpreted path. The
// stored location is a placeholder template: '$$' means a literal
// '$', so the connect path interprets a typed path like
// 'data$$file.csv' as 'data$file.csv'. When the literal file exists
// and the interpreted one doesn't, the user meant the literal file
// and forgot to escape; erroring now names the real path, rather than
// failing later with an error citing a path the user never typed.
func checkPathEscape(typedPath string) error {
	interpreted := secret.Unescape(typedPath)
	if interpreted == typedPath {
		return nil
	}
	if ioz.IsPathToRegularFile(typedPath) && !ioz.IsPathToRegularFile(interpreted) {
		return errz.Errorf(
			"location contains %q, which sq interprets as an escaped literal '$': "+
				"a file exists at %s, but the interpreted path %s does not",
			"$$", typedPath, interpreted,
		)
	}
	return nil
}

// fileDBPath returns the file path component of a munged file-DB
// location (sqlite3:///path, duckdb:///path) and true, or ("", false)
// for other driver types and for non-file forms (e.g. duckdb
// ":memory:").
func fileDBPath(typ drivertype.Type, loc string) (string, bool) {
	src := &source.Source{Location: location.Parse(typ, loc)}
	if typ == drivertype.SQLite {
		p, err := sqlite3.PathFromLocation(src)
		return p, err == nil
	}
	if typ == drivertype.DuckDB {
		p, err := duckdb.PathFromLocation(src)
		return p, err == nil
	}
	return "", false
}

// wrapBareSecretURI normalizes location forms that look like a URL but
// whose scheme belongs to an external secret resolver. Today that means
// 1Password: "op://vault/item/field" (the literal "Copy Secret Reference"
// output from the op CLI and 1Password's app UI) is rewritten as
// "${op://vault/item/field}" so the rest of the add flow treats it as
// a placeholder. The bare form is unambiguous because "op" is not a sq
// database driver scheme.
//
// Other resolver schemes (env, file, keyring) don't have a URL-style
// "scheme://" form so there is nothing to normalize for them: their bare
// natural forms ("VAR", "/path/to/file", "abc") are not URL-shaped.
func wrapBareSecretURI(loc string) string {
	if strings.HasPrefix(loc, "op://") {
		return "${" + loc + "}"
	}
	return loc
}

// classifyDatabricksForAdd returns loc in canonical Databricks form if it is
// a Databricks location in a form that location.ClassifyDatabricks
// recognizes, such as a raw DSN or a JDBC URL. Otherwise it returns loc
// unchanged. The precedence is:
//
//   - an explicit --driver naming another type wins: the classifier
//     doesn't run;
//   - when probeFiles is true, an existing local file takes precedence;
//   - otherwise the classifier runs.
//
// With --driver databricks, the classifier runs strictly, even over an
// existing file of the same name: an input that isn't a valid Databricks
// location is an error. A whole-location placeholder is never classified
// here; its resolved value is canonicalized at connect time.
func classifyDatabricksForAdd(cmd *cobra.Command, loc string, probeFiles bool) (string, error) {
	var strict bool
	if cmdFlagChanged(cmd, flag.AddDriver) {
		val, _ := cmd.Flags().GetString(flag.AddDriver)
		if drivertype.Type(strings.TrimSpace(val)) != drivertype.Databricks {
			return loc, nil
		}
		strict = true
	}

	if probeFiles && !strict && (ioz.IsPathToRegularFile(loc) || ioz.IsPathToRegularFile(secret.Unescape(loc))) {
		return loc, nil
	}

	canonical, ok, err := location.ClassifyDatabricks(loc, strict)
	if err != nil {
		return "", err
	}
	if !ok {
		return loc, nil
	}
	return canonical, nil
}

// resolveDriverType determines the driver type for a `sq add` invocation.
// Three branches, in priority order:
//
//   - --driver was passed: use it verbatim, no detection or resolution.
//   - loc contains a ${...} placeholder: resolve it via the secret
//     registry and detect the driver from the resolved URL. The resolved
//     value is used only for inspection here; it is never persisted to
//     YAML (loc itself is what lands as the Location).
//   - otherwise: detect driver from loc directly.
//
// --driver and --skip-verify are orthogonal. --driver suppresses the
// add-time inference resolve (this function's job); --skip-verify
// suppresses the post-add ping (handled in execSrcAdd). The resolve
// failure hint below disambiguates them — users sometimes assume
// --skip-verify alone covers both, but it does not.
func resolveDriverType(
	ctx context.Context, ru *run.Run, cmd *cobra.Command,
	handle, loc string, hasPlaceholder bool,
) (drivertype.Type, error) {
	if cmdFlagChanged(cmd, flag.AddDriver) {
		val, _ := cmd.Flags().GetString(flag.AddDriver)
		return drivertype.Type(strings.TrimSpace(val)), nil
	}

	if hasPlaceholder {
		resolved, err := ru.SecretRegistry.Expand(ctx, loc)
		if err != nil {
			return "", errz.Wrapf(err,
				"resolve %s (pass --%s to skip resolution; --%s alone only skips the post-add ping)",
				redactUntyped(loc), flag.AddDriver, flag.SkipVerify)
		}
		// Infer the driver directly from the scheme of a resolved DSN.
		typ, err := driverTypeFromResolved(ctx, ru, handle, resolved)
		if err != nil || typ == drivertype.None {
			// Show a generic error with the redacted template.
			shown := redactUntyped(loc)
			return "", errz.Errorf(
				"could not infer driver from %s: resolved value is not a DSN. "+
					"Either store a full DSN in the secret (e.g. postgres://alice:pw@db/sakila), "+
					"compose the placeholder into a DSN (e.g. postgres://alice:%s@db/sakila), "+
					"or pass --%s",
				shown, shown, flag.AddDriver,
			)
		}
		return typ, nil
	}

	// Detect from the template-interpreted bytes ('$$' reduced to '$'),
	// not the raw typed bytes: extension-based detection is unaffected,
	// but the byte-sniffing fallback opens the path, and it must read
	// the same file the connect path will open.
	interpreted := secret.Unescape(loc)
	if location.KindOf(interpreted) == location.KindHTTP {
		// DetectType can send a request with the location's secrets. Don't do this for
		// a database: without its type, its driver's name could be masked too.
		location.ParseLiteral(drivertype.None, interpreted).RegisterSecrets(ru.SecretRegistry.Scrubber(), nil)
	}
	typ, err := ru.Files.DetectType(ctx, handle, interpreted)
	if err != nil {
		if interpreted != loc {
			// Explain the interpretation without quoting the location,
			// which may be a DSN with inline credentials.
			return "", errz.Wrapf(err,
				"location contains %q, which sq interpreted as an escaped literal '$'", "$$")
		}
		return "", err
	}
	if typ == drivertype.None {
		return "", errz.Errorf("unable to determine driver type: use --%s flag", flag.AddDriver)
	}
	return typ, nil
}

// redactUntyped returns loc as an error can show it if sq doesn't know its driver. With no driver
// type, the location package can miss part of a password, unless loc is a URL. So this masks all
// of any other text that can have a login in it, which has a "=" or "@".
func redactUntyped(loc string) string {
	if location.Scheme(loc) == "" {
		text, err := secret.ReplaceRefs(loc, func(int, secret.Ref) string { return "" })
		if err != nil || strings.ContainsAny(text, "=@") {
			return "xxxxx"
		}
	}
	return location.Parse(drivertype.None, loc).String()
}

// driverTypeFromResolved infers a driver type from a placeholder's
// resolved value WITHOUT leaking the value into logs or error
// messages. URL-shaped DSNs (postgres://..., mysql://..., etc.)
// are classified via location.ParseFields alone: DriverType is set by
// scheme without any logging-side-effect path. Other resolved values
// fall through to Files.DetectType.
//
// Errors returned to callers must be generic; in particular,
// callers must NOT wrap them with the resolved string. location.ParseFields's
// own errors may include the bad string, so they're swallowed here.
func driverTypeFromResolved(
	ctx context.Context, ru *run.Run, handle, resolved string,
) (drivertype.Type, error) {
	// A Databricks location in a non-canonical form, such as a JDBC URL,
	// is recognized before ParseFields and DetectType, which don't know those
	// forms. The classifier's errors never include the location.
	if !ioz.IsPathToRegularFile(resolved) {
		_, ok, err := location.ClassifyDatabricks(resolved, false)
		if err != nil {
			return drivertype.None, err
		}
		if ok {
			return drivertype.Databricks, nil
		}
	}

	fields, err := location.ParseFields(resolved)
	if err != nil {
		// Don't propagate err: it may contain the resolved DSN.
		return drivertype.None, errz.New("could not parse resolved location")
	}
	if fields.DriverType != drivertype.None {
		return fields.DriverType, nil
	}
	// Fall back to file detection for locations without a driver scheme. For a
	// remote location, DetectType sends a request with its secrets.
	location.ParseLiteral(drivertype.None, resolved).RegisterSecrets(ru.SecretRegistry.Scrubber(), nil)
	return ru.Files.DetectType(ctx, handle, resolved)
}

// validateKeyringLocation returns an error if --store keyring has nothing to store
// for loc, or loc is malformed. Arg hasPassword is true if there's a password to add
// to it, from --password: a preview can check for that flag without reading the
// password. The error doesn't show loc.
func validateKeyringLocation(loc location.Loc, hasPassword bool) error {
	if !hasPassword && !loc.HasSecret() {
		return errz.Errorf(
			"--%s %s requires a password or other secret in the location, or --%s",
			flag.AddStore, flag.AddStoreKeyring, flag.PasswordPrompt,
		)
	}
	if err := checkMalformedLocation(loc); err != nil {
		return err
	}
	if hasPassword && !isURLLocation(loc.Reveal()) {
		return errz.Errorf("--%s %s requires a URL location", flag.AddStore, flag.AddStoreKeyring)
	}
	return nil
}

// checkMalformedLocation returns an error if loc's driver can't parse it. In the
// keyring, a malformed location is hard to find and fix. The error says what's wrong,
// but doesn't quote loc, because any part of it could be the password.
func checkMalformedLocation(loc location.Loc) error {
	switch loc.Type() { //nolint:exhaustive // the rest are checked with net/url
	case drivertype.Pg:
		// Postgres accepts some URLs that net/url doesn't, such as one with several hosts.
		return loc.Err()
	case drivertype.SQLite, drivertype.DuckDB:
		return nil // It's a path, so "%" is only a character.
	}
	text := loc.Reveal()
	if scheme, _, ok := strings.Cut(text, "://"); !ok || strings.ContainsAny(scheme, "=;/ ") {
		return nil // It isn't a URL, but a param of a keyword string can be one.
	}
	if _, err := url.Parse(text); err != nil {
		return errz.Wrap(httpz.URLErrorReason(err), "malformed location")
	}
	return nil
}

// applyKeyring writes the resolved DSN to the OS keyring at a fresh
// opaque ID and returns "${keyring:<id>}" as the new Location.
//
// Preconditions enforced here (per the Form B contract):
//   - loc must not be malformed.
//   - A secret must be available. Either:
//     (a) loc already has one, in which case it is stored
//     verbatim; or
//     (b) passwd is non-empty (the caller has read -p / piped stdin),
//     in which case it is spliced into loc's userinfo before storage,
//     and loc must have a host.
//
// No prompting fallback. An earlier version called readPassword
// silently when neither (a) nor (b) held; that path hung non-interactive
// callers and produced incomplete keyring entries on /dev/null-style
// stdin. Require the user to opt into prompting via the explicit -p
// flag instead.
// applyKeyring returns (newLoc, mintedID, err). On success, mintedID
// is the keyring path the caller is responsible for rolling back if
// any downstream step before the config is persisted fails — leaving
// the entry behind would orphan it. On error, mintedID is "" and the
// caller has nothing to clean up.
func applyKeyring(ctx context.Context, ru *run.Run, typ drivertype.Type, loc string, passwd []byte) (
	newLoc, mintedID string, err error,
) {
	if err = validateKeyringLocation(location.Parse(typ, loc), len(passwd) > 0); err != nil {
		return loc, "", err
	}

	// The typed loc is a placeholder template ('$$' means a literal
	// '$'; zero refs guaranteed by the caller), but the keyring slot
	// holds a literal that Registry.Expand splices raw at connect.
	// Convert to literal form now, before the raw literal password is
	// spliced in below.
	loc = secret.Unescape(loc)

	if len(passwd) > 0 {
		var spliced string
		spliced, err = location.WithPassword(loc, string(passwd))
		if err != nil {
			return loc, "", err
		}
		loc = spliced
	}

	// The stored location is the bare keyring placeholder, which
	// ValidateSource can't see into, so validate the location here,
	// before it is stored.
	drvr, err := ru.DriverRegistry.DriverFor(typ)
	if err != nil {
		return loc, "", err
	}
	// loc is unescaped already, so it isn't a template.
	probe := &source.Source{Location: location.ParseLiteral(typ, loc)}
	if _, err = drvr.ValidateSource(probe); err != nil {
		return loc, "", err
	}

	kr := keyring.NewStore()
	var id string
	id, err = kr.NewID(ctx)
	if err != nil {
		return loc, "", errz.Wrap(err, "mint keyring id")
	}

	if err = kr.Set(ctx, id, loc); err != nil {
		return loc, "", errz.Wrap(err, "write to keyring")
	}

	return "${keyring:" + id + "}", id, nil
}

// isURLLocation reports whether loc parses as a URL with a non-empty
// scheme and host. File paths, sqlite/Excel/CSV paths, and any other
// non-URL Location returns false.
func isURLLocation(loc string) bool {
	u, err := url.Parse(loc)
	return err == nil && u.Scheme != "" && u.Host != ""
}

// absolutizeFilePath is a secret.RewritePlaceholders callback: for
// the "file" scheme it returns filepath.Abs(path) when path is bare
// relative (e.g. "./pg.dsn", "pg.dsn", "../shared/pw"). Paths that
// are already usable by the file resolver — absolute, ~/-prefixed,
// or the file:/// URI form — pass through unchanged so user intent
// is preserved (e.g. "~/" stays portable across users). Other
// schemes are no-ops: their path bodies have semantics this helper
// has no business interpreting.
//
// The expansion uses os.Getwd at add time and is captured once;
// later moves of the user's working directory don't affect a source
// already added.
func absolutizeFilePath(_ context.Context, scheme, path string) (string, error) {
	if scheme != "file" || path == "" {
		return path, nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		return path, nil
	}
	if strings.HasPrefix(path, "//") {
		// Covers ${file:///abs/...} URI-empty-authority sugar and the
		// rejected file://host/... remote form. Either way, leave for
		// the file resolver to interpret.
		return path, nil
	}
	if filepath.IsAbs(path) {
		return path, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path, errz.Wrapf(err, "absolutize relative file path %q", path)
	}
	return abs, nil
}

// detectConnParamsForAdd runs the driver's ConnParamDetector (if
// implemented) against the resolved source and merges any detected
// params into src.Location. It is a no-op when --skip-verify is set
// or when the location contains secret placeholders. The function
// name carries the add-time coupling deliberately: the interface is
// a general capability, but the location rewrite is only legitimate
// here, while the source is being established and nothing yet
// references it. Arg baseOpts is the base config options, which apply to
// the probe under src's own options, but aren't added to src.
func detectConnParamsForAdd(ctx context.Context, cmd *cobra.Command, reg *secret.Registry,
	drvr driver.Driver, src *source.Source, baseOpts options.Options,
) error {
	if cmdFlagIsSetTrue(cmd, flag.SkipVerify) {
		return nil
	}
	detector, ok := drvr.(driver.ConnParamDetector)
	if !ok {
		return nil
	}

	// Placeholder-bearing locations are skipped: detected params
	// would have to be merged into a stored form whose URL structure
	// is opaque (e.g. a bare "${keyring:abc}"), which would require
	// composition-aware rewriting of the stored value. Such sources
	// get the standard connection-error hints instead. This mirrors
	// ValidateSource, which also skips grammar checks for placeholders.
	refs, err := src.Location.Refs()
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		lg.FromContext(ctx).Debug("Conn param detection skipped: placeholder location",
			lga.Src, src.Handle)
		return nil
	}

	// len(refs) == 0 is guaranteed by the early return above, so
	// ResolveSourceSecrets only unescapes "$$", and adds src's secrets to
	// the registry's scrubber.
	probeSrc, err := driver.ResolveSourceSecrets(ctx, reg, src)
	if err != nil {
		return err
	}
	probeSrc = driver.SourceWithBaseOptions(probeSrc, baseOpts)
	params, err := detector.DetectConnParams(ctx, probeSrc)
	if err != nil {
		return err
	}
	params = filterToAdvertisedParams(ctx, drvr, src, params)
	if len(params) == 0 {
		return nil
	}

	mergedLoc, err := location.MergeQuery(src.Location.Reveal(), params)
	if err != nil {
		return err
	}
	src.Location = src.Location.WithText(mergedLoc)
	lg.FromContext(ctx).Debug("Conn param detection rewrote location",
		lga.Src, src.Handle, lga.Loc, src.Location.Display())
	return nil
}

// filterToAdvertisedParams enforces the ConnParamDetector contract
// clause that detected keys must be a subset of the keys advertised
// by SQLDriver.ConnParams. A violation is a driver bug: the
// offending keys are dropped with a warning rather than failing the
// user's add.
func filterToAdvertisedParams(ctx context.Context, drvr driver.Driver,
	src *source.Source, params url.Values,
) url.Values {
	if len(params) == 0 {
		return params
	}
	sqlDrvr, ok := drvr.(driver.SQLDriver)
	if !ok {
		// A non-SQL driver advertises no conn params, so no detected
		// key can be validated against the subset invariant: drop
		// them all rather than persisting unvetted params.
		lg.FromContext(ctx).Warn(
			"Detected conn params from non-SQL driver; dropping all",
			lga.Src, src.Handle,
		)
		return url.Values{}
	}
	advertised := sqlDrvr.ConnParams()
	out := url.Values{}
	for k, vs := range params {
		if _, ok := advertised[k]; !ok {
			lg.FromContext(ctx).Warn(
				"Detected conn param not advertised by driver; dropping",
				lga.Src, src.Handle, lga.Key, k,
			)
			continue
		}
		out[k] = vs
	}
	return out
}

// readPassword reads piped input silently. Interactive prompts go to stderr
// so stdout contains only the command result.
func readPassword(ctx context.Context, ru *run.Run) ([]byte, error) {
	if ctx.Err() != nil {
		// Don't show the prompt.
		return nil, errz.Err(context.Cause(ctx))
	}

	stdin := ru.Stdin
	stat, err := stdin.Stat()
	if err != nil {
		return nil, errz.Err(err)
	}
	if stat.Mode()&os.ModeCharDevice == 0 {
		var b []byte
		if b, err = awaitInput(ctx, func() ([]byte, error) { return io.ReadAll(stdin) }); err != nil {
			return nil, err
		}
		return bytes.TrimSuffix(b, []byte("\n")), nil
	}

	fmt.Fprintf(ru.ErrOut, "Password: %s ", ru.Writers.PrErr.Hint.Sprint("[ENTER]"))
	defer fmt.Fprintln(ru.ErrOut)

	fd := int(stdin.Fd())
	state, err := term.GetState(fd)
	if err != nil {
		return nil, errz.Err(err)
	}
	echo, err := termz.EchoEnabled(fd)
	if err != nil {
		return nil, err
	}
	passwd, err := awaitInput(ctx, func() ([]byte, error) { return term.ReadPassword(fd) })
	if ctx.Err() != nil {
		restoreTerminal(ctx, fd, state, echo, 100*time.Millisecond)
		return nil, errz.Err(context.Cause(ctx))
	}
	return passwd, err
}

// restoreTerminal restores the terminal fd to state after a call to
// term.ReadPassword is abandoned. ReadPassword turns off echo, and turns it on
// again only when its read returns, which is too late if sq is exiting. The echo
// arg is true if echo was on before the call to ReadPassword.
func restoreTerminal(ctx context.Context, fd int, state *term.State, echo bool, maxWait time.Duration) {
	// ReadPassword runs in another goroutine, and may not have turned off echo
	// yet. If it did so after the terminal was restored, echo would stay off.
	// So wait for echo to go off, but no longer than maxWait: that never happens
	// if ReadPassword didn't start or has already returned. Check echo itself,
	// not the whole state, because Ctrl-C changes another flag on macOS.
	//
	// If echo was already off, it can't show whether ReadPassword has made its
	// other changes, such as turning on line input. So wait for all of maxWait.
	for deadline := time.Now().Add(maxWait); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if on, err := termz.EchoEnabled(fd); err != nil || (echo && !on) {
			break
		}
	}
	lg.WarnIfError(lg.FromContext(ctx), "Restore terminal", term.Restore(fd, state))
}

// awaitInput returns the result of read, which reads user input from stdin.
// If ctx is canceled, it returns the cancellation error at once, even if read
// is still waiting for input. In that case read is left running, so use
// awaitInput only where cancellation ends the command. If ctx is already
// canceled, read isn't called.
func awaitInput[T any](ctx context.Context, read func() (T, error)) (T, error) {
	var zero T
	if ctx.Err() != nil {
		return zero, errz.Err(context.Cause(ctx))
	}

	type result struct {
		val T
		err error
	}
	// The channel is buffered so that the goroutine can exit even if
	// awaitInput has already returned.
	done := make(chan result, 1)
	go func() {
		val, err := read()
		done <- result{val: val, err: err}
	}()

	select {
	case <-ctx.Done():
		return zero, errz.Err(context.Cause(ctx))
	case r := <-done:
		// If both are ready, select picks one at random. Don't act on
		// input after a cancellation.
		if ctx.Err() != nil {
			return zero, errz.Err(context.Cause(ctx))
		}
		return r.val, errz.Err(r.err)
	}
}
