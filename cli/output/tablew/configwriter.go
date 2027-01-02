package tablew

import (
	"context"
	"fmt"
	"io"

	"github.com/samber/lo"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

var _ output.ConfigWriter = (*configWriter)(nil)

// configWriter implements output.ConfigWriter.
type configWriter struct {
	tbl *table
}

// NewConfigWriter returns a new output.ConfigWriter.
func NewConfigWriter(out io.Writer, pr *output.Printing) output.ConfigWriter {
	pr = pr.Scoped(theme.ScopeTable)
	tbl := &table{out: out, pr: pr, header: pr.ShowHeader}
	tbl.reset()
	return &configWriter{tbl: tbl}
}

// Location implements output.ConfigWriter.
func (w *configWriter) Location(path string, origin config.Origin) error {
	fmt.Fprintln(w.tbl.out, path)
	if w.tbl.pr.Verbose && origin != "" {
		w.tbl.pr.Label.Fprint(w.tbl.out, "Origin: ")
		w.tbl.pr.String.Fprintln(w.tbl.out, origin)
	}

	return nil
}

// CacheLocation implements output.ConfigWriter.
func (w *configWriter) CacheLocation(loc string) error {
	_, err := fmt.Fprintln(w.tbl.out, loc)
	return errz.Err(err)
}

// CacheStat implements output.ConfigWriter.
func (w *configWriter) CacheStat(loc string, enabled bool, size int64) error {
	const sp = "  "
	s := loc + sp
	if enabled {
		s += w.tbl.pr.Enabled.Sprint("enabled") + sp
	} else {
		s += w.tbl.pr.Disabled.Sprint("disabled") + sp
	}
	if size == -1 {
		s += w.tbl.pr.Warning.Sprint("(size unavailable)")
	} else {
		s += w.tbl.pr.Muted.Sprintf("(%s)", stringz.ByteSized(size, 1, ""))
	}
	_, err := fmt.Fprintln(w.tbl.out, s)
	return err
}

// Opt implements output.ConfigWriter.
func (w *configWriter) Opt(cfg output.ConfigOptions, opt options.Opt) error {
	o := cfg.Values
	if o == nil || opt == nil {
		return nil
	}

	if !w.tbl.pr.Verbose {
		if !o.IsSet(opt) {
			return nil
		}
		if val := cfg.Value(opt); val == nil {
			fmt.Fprintln(w.tbl.out, w.tbl.renderResultCell(kind.Null, nil))
		} else {
			getOptColor(w.tbl.pr, opt).Fprintln(w.tbl.out, val)
		}
		return nil
	}

	// Copy opt's key only if it's set, so that an unset opt is
	// printed as unset.
	o2 := options.Options{}
	if v, ok := o[opt.Key()]; ok {
		o2[opt.Key()] = v
	}
	reg2 := &options.Registry{}
	reg2.Add(opt)
	cfg.Values = o2
	w.tbl.pr.ShowHeader = w.tbl.pr.Verbose
	return w.doPrintOptions(reg2, cfg)
}

// Options implements output.ConfigWriter.
func (w *configWriter) Options(reg *options.Registry, cfg output.ConfigOptions) error {
	w.tbl.pr.ShowHeader = w.tbl.pr.Verbose
	visible := &options.Registry{}
	visible.Add(reg.VisibleOpts(cfg.Values)...)
	return w.doPrintOptions(visible, cfg)
}

// doPrintOptions prints the options that are set in cfg. If verbose, it also
// prints the others that reg has, even if they're hidden.
func (w *configWriter) doPrintOptions(reg *options.Registry, cfg output.ConfigOptions) error {
	o := cfg.Values
	if o == nil {
		return nil
	}

	t, pr := w.tbl.tblImpl, w.tbl.pr
	showSource := pr.Verbose && cfg.Source != nil
	if pr.ShowHeader {
		headers := []string{"KEY", "VALUE"}
		if pr.Verbose {
			headers = append(headers, "DEFAULT")
		}
		if showSource {
			headers = append(headers, "SOURCE")
		}
		t.SetHeader(headers)
	}
	t.SetColTrans(0, pr.Name.SprintFunc())

	keys := o.Keys()
	if pr.Verbose {
		unset, _ := lo.Difference(reg.Keys(), keys)
		keys = append(keys, unset...)
	}

	rows := make([][]string, 0, len(keys))
	for _, k := range keys {
		opt := reg.Get(k)
		val, set := o[k]
		key := k
		clr := getOptColor(pr, opt)
		switch {
		case opt == nil:
			// Keep unrecognized settings visible for repair.
			clr = pr.Error
		case showSource && !set:
			val = opt.GetAny(nil)
		case val == nil && pr.Verbose && !showSource:
			val = ""
		case val == nil:
			val = "NULL"
			clr = pr.Null
		}

		if !set {
			key = pr.Muted.Sprint(k)
		}
		row := []string{key, clr.Sprintf("%v", val)}
		if pr.Verbose {
			var def string
			if opt != nil {
				def = pr.Hint.Sprintf("%v", opt.GetAny(nil))
			}
			row = append(row, def)
		}
		if showSource {
			row = append(row, cfg.Origin(k))
		}
		rows = append(rows, row)
	}
	return w.tbl.appendRowsAndRenderAll(context.TODO(), rows)
}

// SetOption implements output.ConfigWriter.
func (w *configWriter) SetOption(o options.Options, opt options.Opt) error {
	if !w.tbl.pr.Verbose {
		// No output unless verbose
		return nil
	}

	reg2 := &options.Registry{}
	reg2.Add(opt)
	o = options.Options{opt.Key(): opt.GetAny(o)}

	// It's verbose
	o = options.Effective(o, opt)
	w.tbl.pr.ShowHeader = true
	return w.doPrintOptions(reg2, output.ConfigOptions{Values: o})
}

// UnsetOption implements output.ConfigWriter.
func (w *configWriter) UnsetOption(opt options.Opt) error {
	if !w.tbl.pr.Verbose {
		// No output unless verbose
		return nil
	}

	reg := &options.Registry{}
	reg.Add(opt)
	o := options.Options{}

	return w.doPrintOptions(reg, output.ConfigOptions{Values: o})
}

func getOptColor(pr *output.Printing, opt options.Opt) *colorz.Style {
	if opt == nil {
		return pr.Null
	}

	clr := pr.String
	switch opt.(type) {
	case options.Bool:
		clr = pr.Bool
	case options.Int:
		clr = pr.Number
	default:
	}

	return clr
}
