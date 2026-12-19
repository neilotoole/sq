package jsonw

import (
	"io"
	"time"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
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
	return &configWriter{out: out, pr: pr}
}

// CacheLocation implements output.ConfigWriter.
func (w *configWriter) CacheLocation(loc string) error {
	m := map[string]string{"location": loc}
	return writeJSON(w.out, w.pr, m)
}

// CacheStat implements output.ConfigWriter.
func (w *configWriter) CacheStat(loc string, enabled bool, size int64) error {
	type cacheInfo struct { //nolint:govet // field alignment
		Location string `json:"location"`
		Enabled  bool   `json:"enabled"`
		Size     *int64 `json:"size,omitempty"`
	}

	ci := cacheInfo{Location: loc, Enabled: enabled}
	if size != -1 {
		ci.Size = &size
	}

	return writeJSON(w.out, w.pr, ci)
}

// Location implements output.ConfigWriter.
func (w *configWriter) Location(loc string, origin config.Origin) error {
	type cfgInfo struct {
		Location string        `json:"location"`
		Origin   config.Origin `json:"origin,omitempty"`
	}

	c := cfgInfo{
		Location: loc,
		Origin:   origin,
	}

	return writeJSON(w.out, w.pr, c)
}

// verboseOptJSON returns vo with any time.Duration values in its Value and
// DefaultValue fields replaced by their human-readable string form
// (time.Duration.String, e.g. "1m30s"). Durations inside options.Options maps
// are handled by options.Options.MarshalJSON, but VerboseOpt holds the values
// in plain `any` fields, so they must be converted here. The conversion lives
// in this package (not in commonw.NewVerboseOpt) because it applies only to
// JSON output. See https://github.com/neilotoole/sq/issues/791.
func verboseOptJSON(vo commonw.VerboseOpt) commonw.VerboseOpt {
	if d, ok := vo.Value.(time.Duration); ok {
		vo.Value = d.String()
	}
	if d, ok := vo.DefaultValue.(time.Duration); ok {
		vo.DefaultValue = d.String()
	}
	return vo
}

// Opt implements output.ConfigWriter.
func (w *configWriter) Opt(o options.Options, opt options.Opt) error {
	if o == nil || opt == nil {
		return nil
	}

	o2 := options.Options{opt.Key(): o[opt.Key()]}

	if !w.pr.Verbose {
		return writeJSON(w.out, w.pr, o2)
	}

	// Note that o2 is not passed to NewVerboseOpt: it always contains the
	// key, so o2.IsSet would always be true. Pass the real options so that
	// is_set reflects the config.
	vo := verboseOptJSON(commonw.NewVerboseOpt(opt, o))
	return writeJSON(w.out, w.pr, vo)
}

// Options implements output.ConfigWriter.
func (w *configWriter) Options(reg *options.Registry, o options.Options) error {
	if len(o) == 0 && !w.pr.Verbose {
		return nil
	}

	if !w.pr.Verbose {
		return writeJSON(w.out, w.pr, o)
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

	vo := verboseOptJSON(commonw.NewVerboseOpt(opt, o))
	return writeJSON(w.out, w.pr, vo)
}

// UnsetOption implements output.ConfigWriter.
func (w *configWriter) UnsetOption(o options.Options, opt options.Opt) error {
	if !w.pr.Verbose {
		return nil
	}

	vo := verboseOptJSON(commonw.NewVerboseOpt(opt, o))
	return writeJSON(w.out, w.pr, vo)
}
