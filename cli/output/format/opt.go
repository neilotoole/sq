package format

import (
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
)

var _ options.Opt = Opt{}

// NewOpt returns a new format.Opt instance. If validFn is non-nil, it
// is executed against possible values.
func NewOpt(key string, flag *options.Flag, defaultVal Format,
	validFn func(Format) error, usage, help string,
) Opt {
	opt := options.NewBaseOpt(key, flag, usage, help, options.TagOutput)
	return Opt{BaseOpt: opt, defaultVal: defaultVal, validFn: validFn}
}

// Opt is an options.Opt for format.Format.
type Opt struct {
	validFn    func(Format) error
	defaultVal Format
	options.BaseOpt
}

// Process implements options.Processor. It converts matching
// string values in o into format.Format. If no match found,
// the input arg is returned unchanged. Otherwise, a clone is
// returned.
func (op Opt) Process(o options.Options) (options.Options, error) {
	if o == nil {
		return nil, nil //nolint:nilnil
	}

	key := op.Key()
	v, ok := o[key]
	if !ok || v == nil {
		return o, nil
	}

	if _, isFormat := v.(Format); isFormat {
		return o, nil
	}

	f, err := op.convert(v)
	if err != nil {
		return nil, err
	}

	if op.validFn != nil {
		if err = op.validFn(f); err != nil {
			return nil, err
		}
	}

	o = o.Clone()
	o[key] = f
	return o, nil
}

// convert coerces v into a Format. A Format reaches the config only as its
// string form, so Get needs this to avoid silently returning op's default for
// an Options that has not been through Registry.Process. See #1209.
func (op Opt) convert(v any) (Format, error) {
	key := op.Key()
	switch v := v.(type) {
	case Format:
		return v, nil
	case string:
		var f Format
		if err := f.UnmarshalText([]byte(v)); err != nil {
			return "", errz.Wrapf(err, "option {%s} is not a valid {%T}", key, f)
		}
		return f, nil
	default:
		return "", errz.Errorf("option {%s} should be {%T} or {%T} but got {%T}: %v",
			key, Format(""), "", v, v)
	}
}

// GetAny implements options.Opt.
func (op Opt) GetAny(o options.Options) any {
	return op.Get(o)
}

// Default returns the default value of op.
func (op Opt) Default() Format {
	return op.defaultVal
}

// DefaultAny implements options.Opt.
func (op Opt) DefaultAny() any {
	return op.defaultVal
}

// Get returns op's value in o. If o is nil, or no value
// is set, op's default value is returned. The default is also returned if
// the value isn't a valid Format, or if op's validator rejects it.
func (op Opt) Get(o options.Options) Format {
	if o == nil {
		return op.defaultVal
	}

	v, ok := o[op.Key()]
	if !ok || v == nil {
		return op.defaultVal
	}

	f, err := op.convert(v)
	if err != nil {
		return op.defaultVal
	}

	if op.validFn != nil && op.validFn(f) != nil {
		return op.defaultVal
	}

	return f
}
