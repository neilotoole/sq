package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/location"
)

// locCompStdDirective is the standard cobra shell completion directive
// returned by completeAddLocation.
const locCompStdDirective = cobra.ShellCompDirectiveNoSpace | cobra.ShellCompDirectiveKeepOrder

// completeAddLocation provides completion for the "sq add LOCATION" arg.
// Driver-specific URL syntax is declared via driver.LocationShape on
// each SQLDriver; the walker (driver.Walk) consumes typed input
// against a shape and the per-kind suggest helpers generate the
// final candidates.
func completeAddLocation(cmd *cobra.Command, args []string, toComplete string) (
	[]string, cobra.ShellCompDirective,
) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveError
	}

	ctx := cmd.Context()
	ru := run.FromContext(ctx)
	if err := FinishRunInit(ctx, ru); err != nil {
		lg.FromContext(ctx).Error("Init run", lga.Err, err)
		return nil, cobra.ShellCompDirectiveError
	}

	if isDefiniteFilePath(toComplete) {
		return nil, cobra.ShellCompDirectiveDefault
	}

	if isRawDatabricksLoc(toComplete) {
		// sq add rewrites a raw Databricks form (a JDBC URL, or a DSN
		// without the databricks:// prefix) into the canonical form. There
		// is nothing to offer while typing one, and it isn't a file.
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	shapes := collectShapes(ru.DriverRegistry)
	schemeURIs := allSchemeURIs(shapes)

	if toComplete == "" {
		cs := candidateSet{prefix: toComplete}
		cs.add(schemeURIs...)
		cs.add(locCompListFiles(ctx, "")...)
		return cs.build(), locCompStdDirective
	}

	if shape, ok := matchShape(toComplete, shapes); ok {
		drvr, err := ru.DriverRegistry.SQLDriverFor(shape.Type)
		if err != nil {
			lg.FromContext(ctx).Error("Load driver", lga.Err, err)
			return nil, cobra.ShellCompDirectiveError
		}
		m, err := driver.Walk(shape, toComplete)
		if err != nil {
			// Should be unreachable: matchShape already verified the
			// scheme prefix. Log so an unexpected Walk error is
			// diagnosable, then return an empty result with
			// NoFileComp. Surfacing a hard error would interrupt the
			// user's session; falling through to file completion
			// would be wrong because toComplete has already committed
			// to a driver scheme.
			lg.FromContext(ctx).Debug("Walk location", lga.Err, err)
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		src := newLocSuggestions(ru.Config.Collection, shape.Type, lg.FromContext(ctx))
		candidates := generateCandidates(ctx, shape, m, src, drvr)
		// Without NoFileComp, the shell completes filenames if there are
		// no candidates. That helps for an absolute path: the shell can
		// match files that suggestPathFile doesn't list, such as hidden
		// files, or with bash's completion-ignore-case setting.
		//
		// But bash splits words at ":" and "=", and completes only the last
		// part. For "sqlite3://usr/", which is a relative path, it offers
		// the files in "/usr/", and for "bigquery://" the root directory.
		// For "sqlite3:///dir/a:us", it offers the files in the current
		// directory. A Windows path with a drive letter has a ":" too.
		// Bash doesn't split at an escaped or quoted ":" or "=", but
		// toComplete doesn't show that: the escapes and quotes are gone.
		isAbsFile := m.Current == driver.SegPathFile &&
			strings.HasPrefix(m.PathFile, "/") && !strings.ContainsAny(m.PathFile, ":=")
		if len(candidates) == 0 && !isAbsFile {
			return nil, locCompStdDirective | cobra.ShellCompDirectiveNoFileComp
		}
		return candidates, locCompStdDirective
	}

	partial := stringz.FilterPrefix(toComplete, schemeURIs...)
	if len(partial) == 0 {
		return nil, cobra.ShellCompDirectiveDefault
	}

	cs := candidateSet{prefix: toComplete}
	cs.add(partial...)
	cs.add(locCompListFiles(ctx, toComplete)...)
	return cs.build(), locCompStdDirective
}

// isRawDatabricksLoc reports whether s, which may be partial input, is a
// Databricks location in a form other than the canonical databricks://
// form: location.ClassifyDatabricks recognizes it, as valid or invalid. The
// classifier only inspects the text: it makes no network call, and doesn't
// touch the filesystem.
func isRawDatabricksLoc(s string) bool {
	if strings.HasPrefix(s, "databricks://") {
		return false
	}
	_, ok, err := location.ClassifyDatabricks(s, false)
	return ok || err != nil
}

// isDefiniteFilePath reports whether the input could only be a file
// path: starts with a path separator, dot, or tilde.
func isDefiniteFilePath(s string) bool {
	if s == "" {
		return false
	}
	// Tilde for home, dot for relative, slash for Unix-absolute,
	// filepath.IsAbs for Windows-absolute (e.g. C:\foo), and a
	// UNC prefix for shared paths on Windows.
	if s[0] == '.' || s[0] == '~' || s[0] == '/' {
		return true
	}
	if strings.HasPrefix(s, `\\`) {
		return true
	}
	return filepath.IsAbs(s)
}

// collectShapes returns the LocationShape from each registered SQL
// driver. Document drivers (csv/json/xlsx) are skipped because they
// have no scheme-based URL form.
func collectShapes(reg *driver.Registry) []driver.LocationShape {
	var shapes []driver.LocationShape
	for _, d := range reg.Drivers() {
		sqld, ok := d.(driver.SQLDriver)
		if !ok {
			continue
		}
		shape := sqld.LocationShape()
		if len(shape.Schemes) > 0 {
			shapes = append(shapes, shape)
		}
	}
	return shapes
}

// allSchemeURIs returns the "scheme://" form for every scheme across
// all shapes, sorted.
func allSchemeURIs(shapes []driver.LocationShape) []string {
	var s []string
	for _, sh := range shapes {
		for _, sc := range sh.Schemes {
			s = append(s, sc+"://")
		}
	}
	slices.Sort(s)
	return s
}

// matchShape returns the shape whose scheme prefixes toComplete.
// Schemes are tested longest-first so longer scheme prefixes match
// before shorter ones (e.g. distinguishing "sqlserver://" from a
// hypothetical "sql://").
func matchShape(toComplete string, shapes []driver.LocationShape) (
	driver.LocationShape, bool,
) {
	type entry struct {
		prefix string
		shape  driver.LocationShape
	}
	var entries []entry
	for _, sh := range shapes {
		for _, sc := range sh.Schemes {
			entries = append(entries, entry{sc + "://", sh})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		return len(entries[i].prefix) > len(entries[j].prefix)
	})
	for _, e := range entries {
		if strings.HasPrefix(toComplete, e.prefix) {
			return e.shape, true
		}
	}
	return driver.LocationShape{}, false
}

// locCompListFiles completes filenames, mimicking what a shell would
// do. Each candidate starts with toComplete's directory portion
// exactly as typed, so the candidates keep the word's prefix whichever
// separator the user typed. The shell discards candidates that don't
// share that prefix: building them with filepath.Join would rewrite
// "my/" as "my\" on Windows, and every candidate would be dropped.
// Directories are marked with a trailing separator: the last one in
// toComplete, or "/" if it has none. Errors are logged and swallowed.
func locCompListFiles(ctx context.Context, toComplete string) []string {
	dirPrefix, partial, sep := splitDirPrefix(toComplete)
	dir := dirPrefix
	if dir == "" {
		dir = "."
	}

	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		if partial == "" {
			// toComplete names a directory that doesn't exist.
			return nil
		}
		return []string{toComplete}
	}

	names, err := ioz.ReadDir(dir, false, true, false)
	if err != nil {
		lg.FromContext(ctx).Warn("Read dir", lga.Path, dir, lga.Err, err)
	}

	files := make([]string, 0, len(names))
	for _, name := range names {
		if !strings.HasPrefix(name, partial) {
			continue
		}
		if sep != "/" {
			// ioz.ReadDir marks dirs with "/".
			if trimmed, ok := strings.CutSuffix(name, "/"); ok {
				name = trimmed + sep
			}
		}
		files = append(files, dirPrefix+name)
	}
	return files
}

// splitDirPrefix splits p after its last path separator. It returns
// the directory portion (including that separator), the remainder,
// and the separator. If p has no separator, dirPrefix is empty and sep
// is "/". Both '/' and '\' are separators on Windows; only '/' is
// elsewhere, as '\' is a legal filename character.
func splitDirPrefix(p string) (dirPrefix, partial, sep string) {
	for i := len(p) - 1; i >= 0; i-- {
		if os.IsPathSeparator(p[i]) {
			return p[:i+1], p[i+1:], p[i : i+1]
		}
	}
	return "", p, "/"
}
