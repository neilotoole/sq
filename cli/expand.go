package cli

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

// This file implements the --expand flag's location expansion. The
// expansion is applied centrally in the writer layer: newWriters wraps
// the writers that print source locations (Source, Ping, Metadata) in
// the expand decorators from expand_writer.go, so any command that
// prints a location honors --expand without per-command code. The
// matrix is:
//
//	raw -> [expand?] -> [redact?] -> displayed
//
// where the redact step is the writer impls' pr.Redact handling.

// expandLocation returns loc with ${scheme:path} placeholders expanded
// via ru.SecretRegistry. The result is resolved (see location.Loc.Resolved),
// with lenient fallback: a resolver error is swallowed (logged at debug
// level) and loc is returned unchanged, still a template. Context
// cancellation propagates as an error (a partial expansion under
// user-driven cancellation is not a "this source's keyring is offline"
// situation), as does a placeholder parse error: parse errors are user
// config bugs (e.g. "${env}" missing the colon) and must surface so the
// user can fix them; swallowing them silently would hide a config break
// behind the lenient-resolver fallback. The handle arg is used only for
// error and log context.
//
// A loc that's already resolved is returned as it is: its text is literal, so
// expanding it would unescape "$$" a second time and take placeholder-shaped
// text for a placeholder.
func expandLocation(ctx context.Context, ru *run.Run, handle string, loc location.Loc,
) (location.Loc, error) {
	if loc.Resolved() {
		return loc, nil
	}

	// ExtractRefs is what classifies a parse error (strict) from a
	// resolver error (lenient): Registry.Expand below collapses both
	// into an undifferentiated error, so the placeholder syntax is
	// parsed here first to surface parse errors before the lenient
	// resolver branch can swallow them. The re-parse inside Expand is
	// the accepted cost of that classification; do not drop this call.
	if _, parseErr := loc.Refs(); parseErr != nil {
		return location.Loc{}, errz.Wrapf(parseErr, "expand %s", handle)
	}

	expanded, expandErr := ru.SecretRegistry.Expand(ctx, loc.Reveal())
	if expandErr != nil {
		if errors.Is(expandErr, context.Canceled) || errors.Is(expandErr, context.DeadlineExceeded) {
			return location.Loc{}, errz.Err(expandErr)
		}
		// Lenient resolver failure: keep the placeholder verbatim and
		// log at debug level. The verbatim placeholder may itself be
		// hidden downstream (e.g. a placeholder inside a URL password
		// slot is masked by the redact filter when --reveal is off),
		// so the debug log is the reliable signal for operators
		// running with SQ_LOG=debug.
		lg.FromContext(ctx).Debug("expand: leaving placeholder verbatim",
			lga.Src, handle,
			lga.Err, expandErr)
		return loc, nil
	}
	return location.ParseLiteral(loc.Type(), expanded), nil
}

// expandSourceLocation expands src.Location in place via expandLocation,
// unless src's location is already resolved, in which case it is left
// unchanged. It does NOT check the --expand flag; callers gate on that.
// This is the single skip+expand site shared by maybeExpandSource and
// maybeExpandCollection (and, via the former, maybeExpandGroup).
func expandSourceLocation(ctx context.Context, ru *run.Run, src *source.Source) error {
	if src == nil || src.Location.Resolved() {
		return nil
	}
	loc, err := expandLocation(ctx, ru, src.Handle, src.Location)
	if err != nil {
		return err
	}
	src.Location = loc
	return nil
}

// maybeExpandCollection returns coll unchanged when --expand is not set
// on cmd. Otherwise it returns a deep clone whose source Locations have
// each been passed through expandSourceLocation (lenient on resolver
// error, strict on parse error and context cancellation; see
// expandLocation). Already-resolved sources are skipped.
//
// See also: maybeExpandSource for the single-source variant.
func maybeExpandCollection(ctx context.Context, ru *run.Run, cmd *cobra.Command,
	coll *source.Collection,
) (*source.Collection, error) {
	if !cmdFlagIsSetTrue(cmd, flag.Expand) || coll == nil {
		return coll, nil
	}

	clone := coll.Clone()
	for _, src := range clone.Sources() {
		if err := expandSourceLocation(ctx, ru, src); err != nil {
			return nil, err
		}
	}
	return clone, nil
}

// maybeExpandSource is the single-source variant of
// maybeExpandCollection. Same semantics: --expand unset returns input
// verbatim; --expand set returns a cloned source with the location
// expanded, lenient on resolver error, propagating parse errors and
// context cancellation. A source whose location is already resolved is
// returned unchanged.
func maybeExpandSource(ctx context.Context, ru *run.Run, cmd *cobra.Command,
	src *source.Source,
) (*source.Source, error) {
	if !cmdFlagIsSetTrue(cmd, flag.Expand) || src == nil || src.Location.Resolved() {
		return src, nil
	}

	clone := src.Clone()
	if err := expandSourceLocation(ctx, ru, clone); err != nil {
		return nil, err
	}
	return clone, nil
}

// maybeExpandGroup is the source.Group variant of maybeExpandSource.
// When --expand is set on cmd, it returns a clone of g whose sources
// (recursively, including subgroups) have been expanded via
// maybeExpandSource. source.Group.Record walks the group the same way
// when a writer encodes it.
func maybeExpandGroup(ctx context.Context, ru *run.Run, cmd *cobra.Command,
	g *source.Group,
) (*source.Group, error) {
	if !cmdFlagIsSetTrue(cmd, flag.Expand) || g == nil {
		return g, nil
	}

	clone := &source.Group{Name: g.Name, Active: g.Active}
	if g.Sources != nil {
		clone.Sources = make([]*source.Source, len(g.Sources))
		for i, src := range g.Sources {
			expanded, err := maybeExpandSource(ctx, ru, cmd, src)
			if err != nil {
				return nil, err
			}
			clone.Sources[i] = expanded
		}
	}
	if g.Groups != nil {
		clone.Groups = make([]*source.Group, len(g.Groups))
		for i, sub := range g.Groups {
			expanded, err := maybeExpandGroup(ctx, ru, cmd, sub)
			if err != nil {
				return nil, err
			}
			clone.Groups[i] = expanded
		}
	}
	return clone, nil
}
