package kind

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// firstLayout returns the first of time kind k's layouts that parses s, as
// the detector does for a column's first value.
func firstLayout(k Kind, s string) (ok bool, layout string) {
	if s == "" {
		return false, ""
	}

	for _, l := range timeLayouts[k] {
		if _, err := time.Parse(l, s); err == nil {
			return true, l
		}
	}

	return false, ""
}

func detectKindTime(s string) (bool, string)     { return firstLayout(Time, s) }
func detectKindDate(s string) (bool, string)     { return firstLayout(Date, s) }
func detectKindDatetime(s string) (bool, string) { return firstLayout(Datetime, s) }

func TestDetectKindDatetime(t *testing.T) {
	denver, err := time.LoadLocation("America/Denver")
	require.NoError(t, err)
	tm := time.Date(1989, 11, 9, 15, 17, 59, 123456700, denver)

	for _, f := range datetimeFormats {
		t.Run(tu.Name(f), func(t *testing.T) {
			s := tm.Format(f)

			ok, gotF := detectKindDatetime(s)
			assert.True(t, ok)

			t.Logf("%25s   %s   %s", f, s, gotF)
			_ = gotF
			assert.Equal(t, f, gotF)
		})
	}
}

func TestDetectKindDate(t *testing.T) {
	valid := []string{
		"2006-01-02",
		"02 Jan 2006",
		"2006-01-02",
		"01-02-06",
		"01-02-2006",
		"02-Jan-2006",
		"2-Jan-2006",
		"2-Jan-06",
		"Jan  2, 2006",
		"Jan 2, 2006",
		"January 2, 2006",
		"02/Jan/06",
		"2/Jan/06",
		"Monday, January 2, 2006",
		"Mon, January 2, 2006",
	}

	for i, input := range valid {
		t.Run(tu.Name("valid", i, input), func(t *testing.T) {
			t.Log(input)
			ok, gotF := detectKindDate(input)
			require.True(t, ok)

			tm, err := time.Parse(gotF, input)
			require.NoError(t, err)
			t.Log(tm)
		})
	}

	invalid := []string{
		"not a date",
		"",
		"2006",
		"January",
		"Monday",
	}

	for i, input := range invalid {
		t.Run(tu.Name("invalid", i, input), func(t *testing.T) {
			t.Log(input)
			ok, gotF := detectKindDate(input)
			require.False(t, ok)
			require.Empty(t, gotF)
		})
	}
}

func TestDetectKindTime(t *testing.T) {
	valid := []string{
		"3:17 PM",
		"3:17PM",
		"3:17 PM",
		"3:17pm",
		"15:17",
		"15:17:59",
		"3:17",
		"03:17",
	}

	for i, input := range valid {
		t.Run(tu.Name("valid", i, input), func(t *testing.T) {
			t.Log(input)
			ok, gotF := detectKindTime(input)
			require.True(t, ok)

			tm, err := time.Parse(gotF, input)
			require.NoError(t, err)
			t.Log(tm)
		})
	}

	invalid := []string{
		"not a time",
		"",
		"3",
		"15",
		"15 17",
		"02-Jan-2006",
	}

	for i, input := range invalid {
		t.Run(tu.Name("invalid", i, input), func(t *testing.T) {
			t.Log(input)
			ok, gotF := detectKindTime(input)
			require.False(t, ok)
			require.Empty(t, gotF)
		})
	}
}

func TestIsPlainNumber(t *testing.T) {
	yes := []string{
		"0", "42", "-7", "+3", "007", "1.5", "-1.5", ".5", "5.", "-.5", "+5.",
		"1e5", "1E5", "2.5e-3", "2.5E+3", ".5e1", "5.e1", "123456789012345678901234567890",
	}
	for _, s := range yes {
		require.True(t, isPlainNumber(s), s)
	}

	no := []string{
		"", "+", "-", ".", "+.", "e5", ".e5", "1e", "1e+", "1.2.3", "--1", "+-1", "1-",
		" 1", "1 ", "1,000", "Inf", "-inf", "Infinity", "NaN", "0x10", "0x1p2", "1p2",
		"1_000", "1_000e2", "1e5e5", "abc", "١٢",
	}
	for _, s := range no {
		require.False(t, isPlainNumber(s), s)
	}
}

// TestIsPlainNumber_GoParses verifies that isPlainNumber is never looser than
// Go's number parsing: every string that it accepts, of every string up to
// length 4 over an alphabet of number characters and others that Go accepts
// in a number, strconv.ParseFloat parses too.
func TestIsPlainNumber_GoParses(t *testing.T) {
	const alphabet = "01.eE+-pPxX_ifnay "
	var gen func(prefix string, n int)
	count := 0
	gen = func(prefix string, n int) {
		if isPlainNumber(prefix) {
			count++
			_, err := strconv.ParseFloat(prefix, 64)
			require.NoError(t, err, "%q", prefix)
		}
		if n == 0 {
			return
		}
		for i := 0; i < len(alphabet); i++ {
			gen(prefix+alphabet[i:i+1], n-1)
		}
	}
	gen("", 4)
	require.Positive(t, count)
}
