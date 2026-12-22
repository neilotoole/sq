package jsonw

import (
	"io"
	"math"
	"strconv"
	"time"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/options"
)

var _ output.ConfigWriter = (*configWriter)(nil)

// configWriter implements output.ConfigWriter.
type configWriter struct {
	out io.Writer
	pr  *output.Printing
}

// NewConfigWriter returns a new output.ConfigWriter.
func NewConfigWriter(out io.Writer, pr *output.Printing) output.ConfigWriter {
	pr = pr.Scoped(theme.ScopeJSON)
	return &configWriter{out: out, pr: pr}
}

// CacheLocationInfo identifies the cache directory.
type CacheLocationInfo struct {
	// Location is the path to the cache directory.
	Location string `json:"location"`
}

// CacheInfo reports cache usage.
type CacheInfo struct { //nolint:govet // field order
	// Location is the path to the cache directory.
	Location string `json:"location"`
	// Enabled reports whether ingest caching is enabled by default.
	Enabled bool `json:"enabled"`
	// Size is the total number of bytes, when available.
	Size *int64 `json:"size,omitempty"`
}

// ConfigInfo describes the configuration directory.
type ConfigInfo struct {
	// Location is the path to the configuration directory.
	Location string `json:"location"`
	// Origin indicates how the directory was selected.
	Origin config.Origin `json:"origin,omitempty"`
}

// CacheLocation implements output.ConfigWriter.
func (w *configWriter) CacheLocation(loc string) error {
	m := CacheLocationInfo{Location: loc}
	return writeJSON(w.out, w.pr, m)
}

// CacheStat implements output.ConfigWriter.
func (w *configWriter) CacheStat(loc string, enabled bool, size int64) error {
	ci := CacheInfo{Location: loc, Enabled: enabled}
	if size != -1 {
		ci.Size = &size
	}

	return writeJSON(w.out, w.pr, ci)
}

// Location implements output.ConfigWriter.
func (w *configWriter) Location(loc string, origin config.Origin) error {
	c := ConfigInfo{
		Location: loc,
		Origin:   origin,
	}

	return writeJSON(w.out, w.pr, c)
}

// configValueJSON formats durations as strings (#791) and preserves
// non-finite YAML numbers as strings because JSON can't encode them.
// Hand-edited config can also contain invalid lists and maps.
func configValueJSON(v any) any {
	switch v := v.(type) {
	case time.Duration:
		return v.String()
	case float64:
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return strconv.FormatFloat(v, 'g', -1, 64)
		}
	case []any:
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = configValueJSON(item)
		}
		return items
	case map[string]any:
		m := make(map[string]any, len(v))
		for k, item := range v {
			m[k] = configValueJSON(item)
		}
		return m
	}
	return v
}

func verboseOptJSON(vo commonw.VerboseOpt) commonw.VerboseOpt {
	vo.Value = configValueJSON(vo.Value)
	vo.DefaultValue = configValueJSON(vo.DefaultValue)
	return vo
}

// Opt implements output.ConfigWriter.
func (w *configWriter) Opt(o output.ConfigOptions, opt options.Opt) error {
	if o.Values == nil || opt == nil {
		return nil
	}

	if !w.pr.Verbose {
		return writeJSON(w.out, w.pr, map[string]any{opt.Key(): configValueJSON(o.Values[opt.Key()])})
	}

	vo := verboseOptJSON(commonw.NewVerboseOpt(opt, o))
	return writeJSON(w.out, w.pr, vo)
}

// Options implements output.ConfigWriter.
func (w *configWriter) Options(reg *options.Registry, o output.ConfigOptions) error {
	if len(o.Values) == 0 && !w.pr.Verbose {
		return nil
	}

	if !w.pr.Verbose {
		return writeJSON(w.out, w.pr, configValueJSON(map[string]any(o.Values)))
	}

	opts := reg.Opts()
	m := map[string]commonw.VerboseOpt{}
	for _, opt := range opts {
		m[opt.Key()] = verboseOptJSON(commonw.NewVerboseOpt(opt, o))
	}

	return writeJSON(w.out, w.pr, m)
}

// SetOption implements output.ConfigWriter.
func (w *configWriter) SetOption(o options.Options, opt options.Opt) error {
	if !w.pr.Verbose {
		return nil
	}

	vo := verboseOptJSON(commonw.NewVerboseOpt(opt, output.ConfigOptions{Values: o}))
	return writeJSON(w.out, w.pr, vo)
}

// UnsetOption implements output.ConfigWriter.
func (w *configWriter) UnsetOption(opt options.Opt) error {
	if !w.pr.Verbose {
		return nil
	}

	vo := verboseOptJSON(commonw.NewVerboseOpt(opt, output.ConfigOptions{}))
	return writeJSON(w.out, w.pr, vo)
}
