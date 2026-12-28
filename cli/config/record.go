package config

import (
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

// Record is a [Config] in the form that's written as YAML. It must not implement
// a marshaler: see [source.Record].
type Record struct {
	// Version is the config version. This will allow sq to
	// upgrade config files if needed. It must be a valid semver.
	Version string `yaml:"config.version" json:"config_version"`

	// Options contains default settings, such as output format.
	Options options.Options `yaml:"options" json:"options"`

	// Collection is the set of data sources.
	Collection *source.CollectionRecord `yaml:"collection" json:"collection"`

	// Ext holds sq config extensions, such as user driver config.
	Ext Ext `yaml:"-" json:"-"`
}

// Record returns c as a [Record], which can be encoded, writing each location
// with text: see [source.Source.Record]. It returns nil if c is nil.
func (c *Config) Record(text func(location.Loc) string) *Record {
	if c == nil {
		return nil
	}

	return &Record{
		Version:    c.Version,
		Options:    c.Options.Clone(),
		Collection: c.Collection.Record(text),
		Ext:        c.Ext,
	}
}
