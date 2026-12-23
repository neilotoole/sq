package options_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
)

// TestOptGetRawValue verifies that Opt.Get converts a raw config value, of the
// kind that YAML unmarshalling produces, into the Opt's type. Without this, a
// consumer reading an Options that hasn't been through Registry.Process gets
// the Opt's default instead of the configured value, silently. See #1209.
//
// Each case is asserted twice: once against the raw Options, and once against
// the same Options after processing. Get must agree with itself either way,
// which is the invariant whose absence caused #1165.
// optGetRawValueTests seeds both TestOptGetRawValue and FuzzOptProcess.
var optGetRawValueTests = []struct {
	name string
	opt  options.Opt
	raw  any
	want any
}{
	{
		name: "duration from string",
		opt:  options.NewDuration("d", nil, 2*time.Second, "", ""),
		raw:  "100s",
		want: 100 * time.Second,
	},
	{
		name: "duration already typed",
		opt:  options.NewDuration("d", nil, 2*time.Second, "", ""),
		raw:  90 * time.Second,
		want: 90 * time.Second,
	},
	{
		name: "int from string",
		opt:  options.NewInt("i", nil, 7, nil, "", ""),
		raw:  "42",
		want: 42,
	},
	{
		name: "int from float64",
		opt:  options.NewInt("i", nil, 7, nil, "", ""),
		raw:  float64(42),
		want: 42,
	},
	{
		name: "bool from string",
		opt:  options.NewBool("b", nil, false, "", ""),
		raw:  "true",
		want: true,
	},
	{
		name: "string from int",
		opt:  options.NewString("s", nil, "fallback", nil, "", ""),
		raw:  123,
		want: "123",
	},
	{
		name: "string from bool",
		opt:  options.NewString("s", nil, "fallback", nil, "", ""),
		raw:  true,
		want: "true",
	},
}

func TestOptGetRawValue(t *testing.T) {
	for _, tc := range optGetRawValueTests {
		t.Run(tc.name, func(t *testing.T) {
			key := tc.opt.Key()
			raw := options.Options{key: tc.raw}

			require.Equal(t, tc.want, tc.opt.GetAny(raw),
				"Get must convert the raw value, not fall back to the default")

			reg := &options.Registry{}
			reg.Add(tc.opt)
			processed, err := reg.Process(raw)
			require.NoError(t, err)
			require.Equal(t, tc.want, tc.opt.GetAny(processed),
				"Get must agree with itself on processed and unprocessed options")
		})
	}
}

// TestOptGetUnconvertibleValue verifies that a value that can't be converted
// still yields the Opt's default. Get has no error channel; rejecting a bad
// value remains Process's job.
func TestOptGetUnconvertibleValue(t *testing.T) {
	optDur := options.NewDuration("d", nil, 2*time.Second, "", "")
	require.Equal(t, 2*time.Second, optDur.Get(options.Options{"d": "not-a-duration"}))

	optInt := options.NewInt("i", nil, 7, nil, "", "")
	require.Equal(t, 7, optInt.Get(options.Options{"i": "not-an-int"}))

	optBool := options.NewBool("b", nil, false, "", "")
	require.Equal(t, false, optBool.Get(options.Options{"b": "not-a-bool"}))
}

// FuzzOptProcess feeds arbitrary strings, the form a value takes in a
// config file or on the command line, to each Opt type. Process must not
// panic. When Process accepts the value, Get must agree on the raw and
// processed Options (the invariant whose absence caused #1165), and
// processing again must change nothing. When Process rejects it, Get on
// the raw Options must fall back to the default.
func FuzzOptProcess(f *testing.F) {
	opts := []options.Opt{
		options.NewString("s", nil, "fallback", nil, "", ""),
		options.NewInt("i", nil, 7, nil, "", ""),
		options.NewBool("b", nil, false, "", ""),
		options.NewDuration("d", nil, 2*time.Second, "", ""),
	}

	for _, tc := range optGetRawValueTests {
		if s, ok := tc.raw.(string); ok {
			f.Add(s)
		}
	}
	for _, s := range []string{"", "not-a-duration", "not-an-int", "not-a-bool", "-1", "1e3", "1h2m3.5s"} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		for _, opt := range opts {
			raw := options.Options{opt.Key(): s}
			processed, err := opt.Process(raw)
			if err != nil {
				require.Equal(t, opt.DefaultAny(), opt.GetAny(raw),
					"%s: Get must yield the default for a value Process rejects", opt.Key())
				continue
			}

			require.Equal(t, opt.GetAny(raw), opt.GetAny(processed),
				"%s: Get must agree on raw and processed options", opt.Key())

			again, err := opt.Process(processed)
			require.NoError(t, err, opt.Key())
			require.Equal(t, processed, again, opt.Key())
		}
	})
}

// TestIntValidFn verifies that Int.Process invokes the Int's validator on the
// value, whatever form the value arrives in.
func TestIntValidFn(t *testing.T) {
	errInvalid := errors.New("must be at least 1")
	opt := options.NewInt("i", nil, 7, func(i int) error {
		if i < 1 {
			return errInvalid
		}
		return nil
	}, "", "")

	for _, raw := range []any{0, -1, "0", "-1", float64(0)} {
		_, err := opt.Process(options.Options{"i": raw})
		require.Error(t, err, "raw value %#v", raw)
		require.ErrorIs(t, err, errInvalid, "raw value %#v", raw)
	}

	for _, raw := range []any{1, "5", float64(256)} {
		_, err := opt.Process(options.Options{"i": raw})
		require.NoError(t, err, "raw value %#v", raw)
	}
}

// TestIntValidFnGet verifies that Int.Get returns the default for a value that
// the Int's validator rejects, as it does for a value that can't be converted.
// A source's options are loaded without rejecting invalid values, so Get can
// see one that Process would refuse.
func TestIntValidFnGet(t *testing.T) {
	opt := options.NewInt("i", nil, 7, func(i int) error {
		if i < 1 {
			return errors.New("must be at least 1")
		}
		return nil
	}, "", "")

	for _, raw := range []any{0, -1, "0"} {
		require.Equal(t, 7, opt.Get(options.Options{"i": raw}), "raw value %#v", raw)
	}
	require.Equal(t, 3, opt.Get(options.Options{"i": 3}))
	require.Equal(t, 3, opt.Get(options.Options{"i": "3"}))
}

// TestStringValidFnGet verifies that String.Get returns the default for a
// value that the String's validator rejects, as Int.Get does. A config's
// options are loaded without rejecting invalid values, so Get can see one
// that Process would refuse.
func TestStringValidFnGet(t *testing.T) {
	opt := options.NewString("s", nil, "fallback", func(s string) error {
		if s == "bad" {
			return errors.New("invalid")
		}
		return nil
	}, "", "")

	require.Equal(t, "fallback", opt.Get(options.Options{"s": "bad"}))
	require.Equal(t, "good", opt.Get(options.Options{"s": "good"}))
	require.Equal(t, "123", opt.Get(options.Options{"s": 123}),
		"a value converted from another type is still validated, and accepted")
}

// TestIntConvertRange verifies that an Int option rejects a raw value that
// isn't a whole number within the int range, of the kinds YAML unmarshalling
// produces, rather than wrapping or truncating it. Get then returns the
// default, and Process returns an error. See #2158.
func TestIntConvertRange(t *testing.T) {
	const def = 7
	opt := options.NewInt("i", nil, def, nil, "", "")

	testCases := []struct {
		name string
		v    any
		want int // ignored if wantErr
		// wantErr is true if v isn't a valid int value.
		wantErr bool
	}{
		{name: "int_max", v: math.MaxInt, want: math.MaxInt},
		{name: "int64_max", v: int64(math.MaxInt), want: math.MaxInt},
		{name: "uint64_max_int", v: uint64(math.MaxInt), want: math.MaxInt},
		{name: "uint64_over", v: uint64(math.MaxInt) + 1, wantErr: true},
		{name: "uint64_max", v: uint64(math.MaxUint64), wantErr: true},
		{name: "uint_max", v: uint(math.MaxUint), wantErr: true},
		{name: "float64_whole", v: float64(2), want: 2},
		{name: "float64_negative_whole", v: float64(-3), want: -3},
		{name: "float64_fraction", v: 1.5, wantErr: true},
		{name: "float32_fraction", v: float32(1.5), wantErr: true},
		{name: "float64_over", v: 1e300, wantErr: true},
		{name: "float64_under", v: -1e300, wantErr: true},
		{name: "float64_max_int_plus_one", v: -float64(math.MinInt), wantErr: true},
		{name: "float64_nan", v: math.NaN(), wantErr: true},
		{name: "float64_inf", v: math.Inf(1), wantErr: true},
		{name: "string_over", v: "18446744073709551615", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			o := options.Options{"i": tc.v}
			got, err := opt.Process(o)
			if tc.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), "invalid int value for {i}")
				require.Equal(t, def, opt.Get(o), "Get returns the default")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got["i"])
			require.Equal(t, tc.want, opt.Get(o))
		})
	}
}
