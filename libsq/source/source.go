// Package source provides functionality for dealing with data sources.
package source

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

const (
	// StdinHandle is the reserved handle for stdin pipe input.
	StdinHandle = "@stdin"

	// ActiveHandle is the reserved handle for the active source.
	//
	// TODO: it should be possible to use "@0" as the active handle, but
	// the SLQ grammar doesn't currently allow it. Possibly change this
	// value to "@0" after modifying the SLQ grammar.
	ActiveHandle = "@active"

	// ScratchHandle is the reserved handle for the scratch source.
	ScratchHandle = "@scratch"

	// JoinHandle is the reserved handle for the join db source.
	JoinHandle = "@join"

	// MonotableName is the table name used for "mono-table" drivers
	// such as CSV. Thus a source @address_csv will have its
	// data accessible via @address_csv.data.
	MonotableName = "data"
)

// ReservedHandles returns a slice of the handle names that
// are reserved for sq use.
func ReservedHandles() []string {
	return []string{
		"@in", // Possible alias for @stdin
		"@0",  // Possible alias for @stdin
		StdinHandle,
		ActiveHandle,
		ScratchHandle,
		JoinHandle,
	}
}

// IsReservedHandle returns true if handle is one of ReservedHandles, or if
// handle's top-level group has the name of one, as in @stdin/archive. A
// group named "stdin" clashes with the @stdin source that sq adds for piped
// input.
func IsReservedHandle(handle string) bool {
	top, _, _ := strings.Cut(handle, "/")
	return slices.Contains(ReservedHandles(), top)
}

var _ slog.LogValuer = (*Source)(nil)

// Source describes a data source. It can't be encoded directly: encode the
// result of [Source.Record]. Its fields, apart from Location, are documented
// on [Record], which has the same fields in the same order, plus Type, which a
// Source holds in its Location: see [Source.Type].
type Source struct { //nolint:govet // fields are in Record's order
	Handle string

	// Location is a connection URI or file path, and it holds the source's driver
	// type. Printing or logging it shows no secret. To change the type, use
	// [location.Loc.WithType].
	//
	// It's either a template, as in sq.yml, or resolved: see
	// [location.Loc.Resolved]. Code that hands the location to anything external
	// (a driver, a subprocess, a hash) must use the resolved source from
	// driver.ResolveSourceSecrets, not the template.
	Location location.Loc

	Catalog string
	Schema  string
	Options options.Options
}

// Type returns the source's driver type, which is the type of its Location. It
// returns [drivertype.None] if s is nil.
func (s *Source) Type() drivertype.Type {
	if s == nil {
		return drivertype.None
	}
	return s.Location.Type()
}

// MarshalJSON implements json.Marshaler. It always returns an error: encode the
// result of [Source.Record] instead, which chooses how the location is written.
func (s Source) MarshalJSON() ([]byte, error) {
	return nil, errz.New("source: a Source is encoded through its Record")
}

// MarshalYAML implements yaml.Marshaler. It always returns an error: encode the
// result of [Source.Record] instead, which chooses how the location is written.
func (s Source) MarshalYAML() (any, error) {
	return nil, errz.New("source: a Source is encoded through its Record")
}

// LogValue implements slog.LogValuer.
func (s *Source) LogValue() slog.Value {
	if s == nil {
		return slog.Value{}
	}

	attrs := make([]slog.Attr, 3, 5)
	attrs[0] = slog.String(lga.Handle, s.Handle)
	attrs[1] = slog.String(lga.Driver, string(s.Type()))
	attrs[2] = slog.String(lga.Loc, s.Location.String())
	if s.Catalog != "" {
		attrs = append(attrs, slog.String(lga.Catalog, s.Catalog))
	}
	if s.Schema != "" {
		attrs = append(attrs, slog.String(lga.Schema, s.Schema))
	}

	// For really intense debugging, we can log the options.
	// But it's too much for normal logging.
	//
	// if s.Options != nil {
	// 	attrs = append(attrs, slog.Any(lga.Opts, s.Options))
	// }

	return slog.GroupValue(attrs...)
}

// String returns a log/debug-friendly representation.
func (s *Source) String() string {
	if s == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%s|%s|%s", s.Handle, s.Type(), s.Location)
}

// Group returns the source's group. If s is in the root group,
// the empty string is returned.
//
// REVISIT: For root group, should "/" be returned instead of empty string?
func (s *Source) Group() string {
	if s == nil {
		return ""
	}
	return groupFromHandle(s.Handle)
}

func groupFromHandle(h string) string {
	if h == "" {
		return ""
	}
	// Trim the leading @
	h = h[1:]
	i := strings.LastIndex(h, "/")
	if i == -1 {
		return ""
	}

	return h[0:i]
}

// Clone returns a deep copy of s. If s is nil, nil is returned.
func (s *Source) Clone() *Source {
	if s == nil {
		return nil
	}

	return &Source{
		Handle:   s.Handle,
		Location: s.Location,
		Catalog:  s.Catalog,
		Schema:   s.Schema,
		Options:  s.Options.Clone(),
	}
}

// Target returns @handle.tbl. This is often used in log messages.
func Target(src *Source, tbl string) string {
	if src == nil {
		return ""
	}

	return src.Handle + "." + tbl
}

// validSource performs basic checking on source s.
func validSource(s *Source) error {
	if s == nil {
		return errz.New("source is nil")
	}

	err := ValidHandle(s.Handle)
	if err != nil {
		return err
	}

	if s.Location.Empty() {
		return errz.Errorf("%s: location is empty", s.Handle)
	}

	if s.Type() == drivertype.None {
		return errz.Errorf("%s: driver type is empty or unknown: %s", s.Handle, s.Type())
	}

	return nil
}
