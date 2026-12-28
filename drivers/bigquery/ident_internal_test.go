package bigquery

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// identTests are names and their quoted forms. They also seed
// FuzzIdentRoundTrip.
var identTests = []struct{ in, want string }{
	{"actor", "`actor`"},
	{"first name", "`first name`"},
	{"sum(.amount)", "`ǃǃsumǃ28ǃ2eamountǃ29`"},
	{"a`b", "`ǃǃaǃ60b`"},
	{`a\b`, "`ǃǃaǃ5cb`"},
	{"a\tb\x00", "`ǃǃaǃ09bǃ00`"},
	{"€", "`ǃǃǃe2ǃ82ǃac`"}, // One escape for each UTF-8 byte.
	{"é 価 ½ a—b", "`é 価 ½ a—b`"},
	{"#%&'+/:<=>|_-", "`#%&'+/:<=>|_-`"},
	{"", "``"},

	// A wildcard table.
	{"events_*", "`events_*`"},
	{"a*b", "`ǃǃaǃ2ab`"},
	{"a**", "`ǃǃaǃ2aǃ2a`"},

	// The escape character.
	{"aǃ28", "`aǃ28`"},
	{"aǃ(", "`ǃǃaǃc7ǃ83ǃ28`"},
	{"ǃǃx", "`ǃǃǃc7ǃ83ǃc7ǃ83x`"},
	{"ǃǃx*", "`ǃǃǃc7ǃ83ǃc7ǃ83xǃ2a`"},

	// A domain-scoped project.
	{"example.com:my-proj", "`example.com:my-proj`"},
	{"my-co.example.com:proj1", "`my-co.example.com:proj1`"},
	{"example.com:my.proj", "`ǃǃexampleǃ2ecom:myǃ2eproj`"},
	{"example.com:", "`ǃǃexampleǃ2ecom:`"},
	{"Example.com:my-proj", "`ǃǃExampleǃ2ecom:my-proj`"},
	{".a:my-proj", "`ǃǃǃ2ea:my-proj`"},
	{"example.com:my-proj\n", "`ǃǃexampleǃ2ecom:my-projǃ0a`"},
}

func TestEnquote(t *testing.T) {
	for _, tc := range identTests {
		t.Run(tc.in, func(t *testing.T) {
			got := enquote(tc.in)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.in, decodeName(got[1:len(got)-1]))
		})
	}
}

func TestDecodeName_NotEncoded(t *testing.T) {
	// A stored column can have one of these names.
	for _, name := range []string{
		"aǃ28",
		"ǃǃ",
		"ǃǃabc",     // Nothing in it needs encoding.
		"ǃǃaǃ28ǃ",   // An unencoded escape character.
		"ǃǃaǃ28ǃ2",  // An incomplete escape.
		"ǃǃaǃ28ǃzz", // Not hex digits.
		"ǃǃaǃ2A",    // Upper case.
		"ǃǃaǃ28ǃ61", // An encoded legal character.
		"ǃǃaǃff",    // Not UTF-8.
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, name, decodeName(name))
		})
	}

	// The escapes are decoded once: the text that they form isn't an escape.
	require.Equal(t, "(ǃ28", decodeName("ǃǃǃ28ǃc7ǃ8328"))
}

func TestLegalNameRune(t *testing.T) {
	for _, r := range "aZ0_-— é価½\u0301\u01c3‿#%&'+/:<=>|" {
		require.True(t, legalNameRune(r), "%q", r)
	}
	for _, r := range "!\"$()*,.;?@[\\]^`{}~\t\n\x00\u00a0€°“”’😀\u200d" {
		require.False(t, legalNameRune(r), "%q", r)
	}
}

func FuzzIdentRoundTrip(f *testing.F) {
	for _, tc := range identTests {
		f.Add(tc.in)
		f.Add(strings.Trim(tc.want, "`"))
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) {
			t.Skip("not UTF-8")
		}
		quoted := enquote(s)
		require.GreaterOrEqual(t, len(quoted), 2)
		name := quoted[1 : len(quoted)-1]
		require.Equal(t, s, decodeName(name))
		require.Equal(t, "`"+name+"`", quoted)
		require.NotContains(t, name, "`")
		require.NotContains(t, name, `\`)
		if name != s {
			require.True(t, strings.HasPrefix(name, nameMarker))
			require.False(t, strings.ContainsFunc(name, func(r rune) bool { return !legalNameRune(r) }), name)
		}
	})
}
