package duckdb

import (
	"context"
	"database/sql"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

// accessModeKey is the DuckDB DSN query-string key controlling open mode.
const accessModeKey = "access_mode"

// locationParts is a DuckDB location, split up as duckdb-go reads it. See
// parseLocation.
type locationParts struct {
	// params holds the params in query. DuckDB ignores the case of their keys.
	params url.Values

	path  string
	query string

	// ignored is the text after path that duckdb-go ignores: the malformed
	// params, and the fragment.
	ignored string

	// hashInPath is true if path contains "#". Then duckdb-go ignores the
	// location's params.
	hashInPath bool
}

// parseLocation splits loc in the way that duckdb-go does. If sq reads a
// location differently, it can fail to open it read-only (gh2239):
//
//   - duckdb-go gets the params from url.Parse, which ends the query at the first
//     "#", so query leaves out what follows. If the first "#" is in the path,
//     duckdb-go sees no params at all. But it takes the path from the raw
//     location, so it still opens the right file.
//   - duckdb-go skips a malformed param, but uses the others.
//
// It returns false if loc isn't a DuckDB location.
func parseLocation(loc string) (parts locationParts, ok bool) {
	bare, ok := strings.CutPrefix(loc, Prefix)
	if !ok {
		return parts, false
	}
	parts.path, parts.query, _ = strings.Cut(bare, "?")
	parts.hashInPath = strings.Contains(parts.path, "#")
	parts.query, parts.ignored, _ = strings.Cut(parts.query, "#")
	parts.params, _ = url.ParseQuery(parts.query)
	for param := range strings.SplitSeq(parts.query, "&") {
		if _, err := url.ParseQuery(param); err != nil {
			parts.ignored += "&" + param
		}
	}
	return parts, true
}

// checkAccessMode returns an error if src's location sets access_mode=READ_ONLY
// where duckdb-go ignores it, as in "access_mode=READ_ONLY;threads=2", or if it
// also sets access_mode to another value. DuckDB uses only one of the values, and
// so it could open the file for writing. checkAccessMode doesn't work out which
// value that is: if one key is repeated, it's the first, but if the keys differ in
// case, it's random.
//
// It doesn't matter if every value allows writing, or if the database is in
// memory, because then there's nothing to protect. An unknown value, such as
// READONLY, counts as READ_ONLY: DuckDB refuses it if it isn't ignored.
func checkAccessMode(src *source.Source) error {
	if filePathFromLocation(src.Location.Reveal()) == "" {
		return nil
	}

	parts, _ := parseLocation(src.Location.Reveal())
	for _, param := range strings.FieldsFunc(parts.ignored, func(r rune) bool {
		return strings.ContainsRune("&;#?", r)
	}) {
		key, mode, _ := strings.Cut(param, "=")
		if strings.EqualFold(unescapeParam(key), accessModeKey) && !allowsWriting(unescapeParam(mode)) {
			return errz.Errorf("duckdb: cannot open %s: its location sets access_mode where DuckDB ignores it",
				src.Handle)
		}
	}

	var modes []string
	for _, key := range slices.Sorted(maps.Keys(parts.params)) {
		if strings.EqualFold(key, accessModeKey) {
			modes = append(modes, parts.params[key]...)
		}
	}
	i := slices.IndexFunc(modes, func(mode string) bool { return !allowsWriting(mode) })
	if i < 0 {
		return nil
	}
	for _, mode := range modes {
		if !strings.EqualFold(mode, modes[i]) {
			return errz.Errorf("duckdb: cannot open %s: its location sets access_mode to both %s and %s",
				src.Handle, mode, modes[i])
		}
	}
	return nil
}

// allowsWriting returns true if DuckDB opens a file for writing if access_mode
// is mode. It treats AUTOMATIC and UNDEFINED as READ_WRITE.
func allowsWriting(mode string) bool {
	switch strings.ToUpper(mode) {
	case "READ_WRITE", "AUTOMATIC", "UNDEFINED":
		return true
	default:
		return false
	}
}

// unescapeParam returns s, a key or value in a query string, unescaped. If it's
// malformed, it's returned unchanged.
func unescapeParam(s string) string {
	if unescaped, err := url.QueryUnescape(s); err == nil {
		return unescaped
	}
	return s
}

// accessModeParam returns the access_mode param in params, with its key and
// value as the user typed them. DuckDB ignores the case of the key, so params
// can have more than one. DuckDB then uses any one of them, so the least
// restrictive is returned: READ_WRITE if it's there, and READ_ONLY only if there's
// nothing else.
func accessModeParam(params url.Values) (key, mode string, ok bool) {
	for k, vals := range params {
		if !strings.EqualFold(k, accessModeKey) || len(vals) == 0 {
			continue
		}
		// If a key is repeated, duckdb-go uses the first value.
		if !ok || strings.EqualFold(vals[0], "READ_WRITE") ||
			(strings.EqualFold(mode, "READ_ONLY") && !strings.EqualFold(vals[0], "READ_ONLY")) {
			key, mode, ok = k, vals[0], true
		}
	}
	return key, mode, ok
}

// ApplyReadOnlyToLocation returns loc rewritten so that DuckDB opens it
// READ_ONLY, plus a flag reporting whether the rewrite happened. The
// explicit arg distinguishes explicit user intent (the --readonly flag)
// from the implicit read-only hint that non-writing code paths set (e.g.
// sq, inspect, diff, ping, or source validation at add time).
//
// The access_mode policy matrix (values compared case-insensitively):
//   - no access_mode in loc: READ_ONLY appended (implicit and explicit).
//   - access_mode=AUTOMATIC, or UNDEFINED, which DuckDB treats in the same way:
//     overridden to READ_ONLY when explicit (they express no strong
//     preference, while --readonly does); unchanged when implicit.
//   - access_mode=READ_ONLY: unchanged (already read-only).
//   - access_mode=READ_WRITE: unchanged. The user's explicit choice wins;
//     for the explicit --readonly flag, the CLI surfaces the conflict as
//     an error before the driver is reached.
//
// The rewrite is also skipped (loc returned unchanged, changed=false) when:
//   - loc does not start with the duckdb:// scheme. This is defensive:
//     the only caller is the DuckDB driver's own doOpen, which always
//     passes a duckdb-scheme location, but the helper is total.
//   - loc's path component is the in-memory sentinel ":memory:" or is
//     empty: go-duckdb treats both as in-memory (see dsnFromLocation),
//     and an empty in-memory DB can't usefully be opened READ_ONLY.
//   - loc is empty.
//   - loc's file path contains "#": duckdb-go would ignore the param. The
//     caller must refuse such a location if it has to be read-only. See
//     checkReadOnlyPath.
//
// If loc has a fragment after its params, the rewritten location leaves it out,
// because duckdb-go would ignore a param after it.
func ApplyReadOnlyToLocation(loc string, explicit bool) (out string, changed bool) {
	parts, ok := parseLocation(loc)
	if !ok || parts.hashInPath || parts.path == ":memory:" || parts.path == "" {
		return loc, false
	}

	if _, mode, has := accessModeParam(parts.params); has {
		if explicit && (strings.EqualFold(mode, "AUTOMATIC") || strings.EqualFold(mode, "UNDEFINED")) {
			// These default to READ_WRITE for a local file, which
			// would silently defeat --readonly: override it. Re-encoding
			// may reorder params, but only on this rare override path.
			for k := range parts.params {
				if strings.EqualFold(k, accessModeKey) {
					parts.params.Del(k)
				}
			}
			parts.params.Set(accessModeKey, "READ_ONLY")
			return Prefix + parts.path + "?" + parts.params.Encode(), true
		}
		return loc, false
	}

	// Append; preserve existing query string verbatim to avoid
	// reordering or re-escaping the user's params.
	query := parts.query
	if query != "" {
		query += "&"
	}
	return Prefix + parts.path + "?" + query + accessModeKey + "=READ_ONLY", true
}

// opensReadOnly returns true if doOpen, given src and mode, opens the database
// read-only.
func opensReadOnly(src *source.Source, mode driver.AccessMode) bool {
	loc := src.Location.Reveal()
	if mode.IsReadOnly() {
		loc, _ = ApplyReadOnlyToLocation(loc, mode == driver.ModeReadOnlyExplicit)
	}
	parts, ok := parseLocation(loc)
	if !ok || parts.hashInPath || filePathFromLocation(loc) == "" {
		return false
	}
	_, accessMode, _ := accessModeParam(parts.params)
	return strings.EqualFold(accessMode, "READ_ONLY")
}

// checkReadOnlyPath returns an error if src must be opened read-only but can't
// be, because its file path contains "#", and so duckdb-go ignores its params
// (see parseLocation). Escaping the "#" doesn't help: duckdb-go doesn't
// unescape the path. It must be read-only if mode is ModeReadOnlyExplicit, or if
// the location sets access_mode=READ_ONLY. For ModeReadOnly, which is only a
// preference, checkReadOnlyPath returns nil, and the file is opened for writing.
func checkReadOnlyPath(src *source.Source, mode driver.AccessMode) error {
	parts, _ := parseLocation(src.Location.Reveal())
	if !parts.hashInPath {
		return nil
	}
	_, accessMode, _ := accessModeParam(parts.params)
	if mode != driver.ModeReadOnlyExplicit && !strings.EqualFold(accessMode, "READ_ONLY") {
		return nil
	}
	return errz.Errorf("duckdb: cannot open %s read-only: its file path contains '#'", src.Handle)
}

// checkOpenedReadOnly returns an error if db, opened for src, must be read-only
// but isn't. The other checks predict how duckdb-go and DuckDB read src's
// location. This one asks DuckDB, in case that's wrong. It does nothing for an
// in-memory database, which can't be read-only.
func checkOpenedReadOnly(ctx context.Context, src *source.Source, db *sql.DB, mode driver.AccessMode) error {
	if filePathFromLocation(src.Location.Reveal()) == "" {
		return nil
	}
	accessMode, _ := ExplicitAccessMode(src.Location.Reveal())
	if mode != driver.ModeReadOnlyExplicit && !strings.EqualFold(accessMode, "READ_ONLY") {
		return nil
	}

	var readOnly bool
	const q = "SELECT readonly FROM duckdb_databases() WHERE database_name = current_database()"
	if err := db.QueryRowContext(ctx, q).Scan(&readOnly); err != nil {
		return errz.Wrapf(errw(err), "duckdb: check that %s is read-only", src.Handle)
	}
	if !readOnly {
		return errz.Errorf("duckdb: cannot open %s read-only: DuckDB opened it for writing", src.Handle)
	}
	return nil
}

// Compile-time check: driveri implements driver.ReadOnlyConflictDetector.
var _ driver.ReadOnlyConflictDetector = (*driveri)(nil)

// DetectReadOnlyConflict implements driver.ReadOnlyConflictDetector.
// Only an explicit access_mode=READ_WRITE in loc is a hard conflict
// with a read-only request: access_mode=AUTOMATIC is overridden to
// READ_ONLY by the driver when the request is explicit (see
// ApplyReadOnlyToLocation), and READ_ONLY already agrees. The returned
// descriptor echoes the access_mode value as the user typed it.
func (d *driveri) DetectReadOnlyConflict(loc location.Loc) (conflict string, ok bool) {
	parts, _ := parseLocation(loc.Reveal())
	key, mode, has := accessModeParam(parts.params)
	if !has || !strings.EqualFold(mode, "READ_WRITE") {
		return "", false
	}
	return key + "=" + mode, true
}

// Compile-time check: driveri implements driver.ReadOnlyReopener.
var _ driver.ReadOnlyReopener = (*driveri)(nil)

// CanReopenReadOnly implements driver.ReadOnlyReopener. It returns false for
// an in-memory database, for a location that sets access_mode=READ_WRITE, and
// for a file path that contains "#" (see checkReadOnlyPath). It also returns
// false if checkAccessMode refuses loc.
func (d *driveri) CanReopenReadOnly(loc location.Loc) bool {
	text := loc.Reveal()
	if filePathFromLocation(text) == "" {
		return false
	}
	if parts, _ := parseLocation(text); parts.hashInPath {
		return false
	}
	if checkAccessMode(&source.Source{Location: loc}) != nil {
		return false
	}
	_, conflict := d.DetectReadOnlyConflict(loc)
	return !conflict
}

// ExplicitAccessMode returns the access_mode value the user set in loc's
// query string, if any. Value is returned as-is (no case normalization) so
// callers can echo what the user typed in error messages. If loc's file path
// contains "#", duckdb-go ignores the value, but it's still returned, because it
// says what the user wants.
func ExplicitAccessMode(loc string) (mode string, ok bool) {
	parts, _ := parseLocation(loc)
	_, mode, ok = accessModeParam(parts.params)
	return mode, ok
}
