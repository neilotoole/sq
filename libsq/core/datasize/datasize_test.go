package datasize_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/datasize"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/testh/tu"
)

func TestParse(t *testing.T) {
	got, err := datasize.Parse([]byte("10MB"))
	require.NoError(t, err)
	require.Equal(t, datasize.MustParseString("10MB"), got)

	_, err = datasize.Parse([]byte("not_a_size"))
	require.Error(t, err)
}

func TestParseString(t *testing.T) {
	got, err := datasize.ParseString("7KB")
	require.NoError(t, err)
	require.Equal(t, datasize.MustParseString("7KB"), got)

	_, err = datasize.ParseString("bad input")
	require.Error(t, err)
}

func TestMustParse(t *testing.T) {
	require.Equal(t, datasize.MustParseString("1MB"), datasize.MustParse([]byte("1MB")))
	require.Panics(t, func() { datasize.MustParse([]byte("not_a_size")) })
}

func TestMustParseString(t *testing.T) {
	require.Equal(t, datasize.ByteSize(7), datasize.MustParseString("7"))
	require.Panics(t, func() { datasize.MustParseString("not_a_size") })
}

// optTests seeds both TestOpt and, via its string inputs,
// FuzzParseString.
var optTests = []struct {
	key        string
	defaultVal int
	input      any
	want       datasize.ByteSize
	wantErr    bool
}{
	{"int", 8, int(7), 7, false},
	{"int_zero", 8, int(0), 0, false},
	{"int_negative", 8, int(-1), 0, true},
	{"int_min", 8, math.MinInt, 0, true},
	{"uint", 8, uint(7), 7, false},
	{"int64", 8, int64(7), 7, false},
	{"int64_zero", 8, int64(0), 0, false},
	{"int64_negative", 8, int64(-1), 0, true},
	{"int64_min", 8, int64(math.MinInt64), 0, true},
	{"uint64", 8, uint64(7), 7, false},
	{"bytesize", 8, datasize.ByteSize(7), 7, false},
	{"string", 8, "7", 7, false},
	{"string_zero", 8, "0", 0, false},
	{"string_negative", 8, "-1", 0, true},
	{"string_mb", 8, "7MB", datasize.MustParseString("7MB"), false},
	{"string_mb_bad", 8, "7M B ", 0, true},
	{"string_gb", 8, "7GB", datasize.MustParseString("7GB"), false},
	{"string_bad", 8, "not_int", 0, true},
	{"wrong_type", 8, true, 0, true},
	{"nil", 8, nil, 8, false},
}

func TestOpt(t *testing.T) {
	for i, tc := range optTests {
		t.Run(tu.Name(i, tc.key), func(t *testing.T) {
			reg := &options.Registry{}

			opt := datasize.NewOpt(tc.key, nil, datasize.ByteSize(tc.defaultVal), "Use me", "Help me")
			reg.Add(opt)

			o := options.Options{tc.key: tc.input}

			o2, err := reg.Process(o)
			if tc.wantErr {
				require.Error(t, err)
				require.Nil(t, o2)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, o2)

			got := opt.Get(o2)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestOpt_Process_nilAndAbsent covers the early-return branches of Process:
// a nil Options, and an Options that does not contain the opt's key.
func TestOpt_Process_nilAndAbsent(t *testing.T) {
	opt := datasize.NewOpt("size", nil, datasize.ByteSize(8), "Use me", "Help me")

	// Nil Options returns nil, nil.
	got, err := opt.Process(nil)
	require.NoError(t, err)
	require.Nil(t, got)

	// Key absent: input is returned unchanged.
	o := options.Options{"other": "value"}
	got, err = opt.Process(o)
	require.NoError(t, err)
	require.Equal(t, o, got)

	// Key present but nil value: input is returned unchanged.
	o = options.Options{"size": nil}
	got, err = opt.Process(o)
	require.NoError(t, err)
	require.Equal(t, o, got)
}

func TestOpt_Default(t *testing.T) {
	opt := datasize.NewOpt("size", nil, datasize.MustParseString("4MB"), "Use me", "Help me")
	require.Equal(t, datasize.MustParseString("4MB"), opt.Default())
	require.Equal(t, datasize.MustParseString("4MB"), opt.DefaultAny())
}

func TestOpt_Get(t *testing.T) {
	opt := datasize.NewOpt("size", nil, datasize.ByteSize(8), "Use me", "Help me")

	// Nil Options returns the default.
	require.Equal(t, datasize.ByteSize(8), opt.Get(nil))

	// Key absent returns the default.
	require.Equal(t, datasize.ByteSize(8), opt.Get(options.Options{}))

	// Value of the wrong type returns the default.
	require.Equal(t, datasize.ByteSize(8), opt.Get(options.Options{"size": "not_a_bytesize"}))

	// Value of the correct type is returned.
	require.Equal(t, datasize.ByteSize(16), opt.Get(options.Options{"size": datasize.ByteSize(16)}))

	// GetAny delegates to Get.
	require.Equal(t, datasize.ByteSize(16), opt.GetAny(options.Options{"size": datasize.ByteSize(16)}))
}

// TestOptGetRawValue verifies that datasize.Opt.Get converts the raw forms
// that a config file yields. A ByteSize can only reach the config as a string
// or a number, so without this, an unprocessed Options silently yields the
// default size. See #1209.
func TestOptGetRawValue(t *testing.T) {
	opt := datasize.NewOpt("sz", nil, datasize.ByteSize(8), "Use me", "Help me")

	raw := options.Options{"sz": "7"}
	require.Equal(t, datasize.ByteSize(7), opt.Get(raw),
		"Get must convert the raw string, not fall back to the default")

	reg := &options.Registry{}
	reg.Add(opt)
	processed, err := reg.Process(raw)
	require.NoError(t, err)
	require.Equal(t, datasize.ByteSize(7), opt.Get(processed),
		"Get must agree with itself on processed and unprocessed options")

	require.Equal(t, datasize.ByteSize(8), opt.Get(options.Options{"sz": "not-a-size"}),
		"an unconvertible value still yields the default")
}

// TestOpt_negative verifies that a negative integer is rejected with an error
// that names the option and the value, instead of wrapping to a huge unsigned
// size, and that Get falls back to the default. See #2249.
func TestOpt_negative(t *testing.T) {
	opt := datasize.NewOpt("sz", nil, datasize.ByteSize(8), "Use me", "Help me")

	for _, raw := range []any{int(-4096), int64(-4096)} {
		o := options.Options{"sz": raw}

		_, err := opt.Process(o)
		require.Error(t, err, "raw value %#v", raw)
		require.Contains(t, err.Error(), "{sz}")
		require.Contains(t, err.Error(), "-4096")

		require.Equal(t, datasize.ByteSize(8), opt.Get(o), "raw value %#v", raw)
	}
}

// FuzzParseString checks that ParseString never panics, that Opt.Process
// accepts exactly what ParseString accepts and yields the same size, and
// that a parsed size round-trips through ByteSize.String.
func FuzzParseString(f *testing.F) {
	for _, s := range []string{"10MB", "7KB", "1MB", "7", "1.5GB", "10KiB", "not_a_size", "bad input"} {
		f.Add(s)
	}
	for _, tc := range optTests {
		if s, ok := tc.input.(string); ok {
			f.Add(s)
		}
	}

	opt := datasize.NewOpt("size", nil, datasize.ByteSize(8), "Use me", "Help me")

	f.Fuzz(func(t *testing.T, s string) {
		b, err := datasize.ParseString(s)
		o, optErr := opt.Process(options.Options{"size": s})
		if err != nil {
			require.Error(t, optErr)
			return
		}
		require.NoError(t, optErr)
		require.Equal(t, b, opt.Get(o))

		b2, err := datasize.ParseString(b.String())
		require.NoError(t, err)
		require.Equal(t, b, b2)
	})
}
