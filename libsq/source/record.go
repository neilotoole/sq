package source

import (
	"log/slog"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// The records in this file are the forms in which sources are encoded and
// decoded. A record's location is a plain string, so whoever makes a record
// chooses how locations are written. Records must not implement a marshaler:
// sq's colorizing JSON encoder can't colorize a value that does.
//
// Printing or logging a Record redacts its location. The other records don't do
// that, so don't log one whose locations were written with Loc.Reveal.

// Record is a Source in the form that's stored in sq.yml and written as JSON or
// YAML.
type Record struct { //nolint:govet // field order is the output order
	// Handle identifies the source in sq commands, for example "@sakila".
	Handle string `yaml:"handle" json:"handle"`

	// Type identifies the configured driver, for example "postgres" or "csv".
	Type drivertype.Type `yaml:"driver" json:"driver"`

	// Location is a connection URI or file path and may contain secret placeholders.
	//
	// At connect time,
	// ${scheme:path} refs are resolved via the secret registry and
	// "$$" escapes are reduced to a literal "$"; see the
	// libsq/core/secret package doc for the template-vs-literal rules.
	// Code that hands the location to anything external (a driver, a
	// subprocess, a hash) must use the resolved form from
	// driver.ResolveSourceSecrets, not these raw template bytes.
	Location string `yaml:"location" json:"location"`

	// Catalog overrides the database name used in table references.
	//
	// For example, if the SLQ table selector is "actor", the query
	// might be rendered as 'SELECT * FROM actor'. But if Catalog is
	// set to "sakila" and Schema to "dbo", then that same query would
	// be rendered as 'SELECT * FROM sakila.dbo.actor'.
	//
	// Note that although Source.Catalog is not exposed to the end user,
	// this field is used by the SQL renderer to construct table references,
	// especially for SQL Server. Because SQL Server doesn't permit setting the
	// default schema on a per-connection basis, we construct a fully-qualified
	// table reference using the catalog and schema, e.g. "sakila.dbo.actor".
	//
	// See also: Source.Schema.
	Catalog string `yaml:"catalog,omitempty" json:"catalog,omitempty"`

	// Schema overrides the schema name used in table references.
	//
	// See also: Source.Catalog.
	Schema string `yaml:"schema,omitempty" json:"schema,omitempty"`

	// Options contains settings specific to this source. Omitted when empty.
	Options options.Options `yaml:"options,omitempty" json:"options,omitempty"`
}

// Source returns the Source that r holds, whose location is a template. It
// returns nil if r is nil.
func (r *Record) Source() *Source {
	if r == nil {
		return nil
	}

	return &Source{
		Handle:   r.Handle,
		Location: location.Parse(r.Type, r.Location),
		Catalog:  r.Catalog,
		Schema:   r.Schema,
		Options:  r.Options.Clone(),
	}
}

// LogValue implements slog.LogValuer. The location is redacted, so that logging a
// record doesn't show a password.
func (r Record) LogValue() slog.Value {
	return r.literal().LogValue()
}

// String returns a log/debug-friendly representation, with the location
// redacted.
func (r Record) String() string {
	return r.literal().String()
}

// literal returns the Source that r holds, for LogValue and String, which only
// show its location redacted. A record doesn't say if its location is a template
// or resolved, so it's taken as resolved: then a password that looks like a
// placeholder is masked too.
func (r Record) literal() *Source {
	return &Source{
		Handle:   r.Handle,
		Location: location.ParseLiteral(r.Type, r.Location),
		Catalog:  r.Catalog,
		Schema:   r.Schema,
	}
}

// Record returns s as a [Record], which can be encoded, writing the location with
// text: [location.Loc.Display] to mask secrets, or [location.Loc.Reveal] where
// the location must be kept as it is, as in sq.yml. It returns nil if s is nil.
func (s *Source) Record(text func(location.Loc) string) *Record {
	if s == nil {
		return nil
	}

	return &Record{
		Handle:   s.Handle,
		Type:     s.Type(),
		Location: text(s.Location),
		Catalog:  s.Catalog,
		Schema:   s.Schema,
		Options:  s.Options.Clone(),
	}
}

// sourceRecords returns the records of srcs, keeping the difference between a
// nil slice and an empty one, which are encoded differently.
func sourceRecords(srcs []*Source, text func(location.Loc) string) []*Record {
	if srcs == nil {
		return nil
	}

	recs := make([]*Record, len(srcs))
	for i := range srcs {
		recs[i] = srcs[i].Record(text)
	}
	return recs
}

// CollectionRecord is a [Collection] in the form that's stored in sq.yml and
// written as JSON or YAML.
type CollectionRecord struct {
	// ActiveSrc is the active source handle, or an empty string if none is active.
	// The active source can be outside the selected group.
	ActiveSrc string `yaml:"active.source" json:"active.source"`

	// ActiveGroup is the active group path. Both "/" and an empty string indicate the root.
	//
	// The "correct" value is "/", but we also support empty string
	// so that the zero value is useful.
	ActiveGroup string `yaml:"active.group" json:"active.group"`

	// Sources holds the collection's sources.
	Sources []*Record `yaml:"sources" json:"sources"`
}

// GroupRecord is a [Group] in the form that's written as JSON or YAML.
type GroupRecord struct { //nolint:govet // field alignment
	// Name is the full group path, such as "prod/eu". The root group is "/".
	Name string `json:"name" yaml:"name"`

	// Active is true if this is the active group in the set.
	Active bool `json:"active" yaml:"active"`

	// Sources are the direct members of the group.
	Sources []*Record `json:"sources,omitempty" yaml:"sources,omitempty"`

	// Groups lists the immediate subgroups, each with its own sources and subgroups.
	Groups []*GroupRecord `json:"groups,omitempty" yaml:"groups,omitempty"`
}
