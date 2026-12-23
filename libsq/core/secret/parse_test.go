package secret

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// findPlaceholdersTests seeds both TestFindPlaceholders and the fuzz
// targets in this file.
var findPlaceholdersTests = []struct {
	name    string
	in      string
	want    []placeholder
	wantErr string
}{
	{
		name: "none",
		in:   "postgres://alice:hunter2@db/sakila",
	},
	{
		name: "single password placeholder",
		in:   "postgres://alice:${keyring:my_db_pw}@db/sakila",
		want: []placeholder{{
			start: 17, end: 36, scheme: "keyring", path: "my_db_pw",
		}},
	},
	{
		name: "whole dsn placeholder",
		in:   "${keyring:@prod/dsn}",
		want: []placeholder{{
			start: 0, end: 20, scheme: "keyring", path: "@prod/dsn",
		}},
	},
	{
		name: "two placeholders",
		in:   "postgres://${keyring:user}:${keyring:pass}@db/sakila",
		want: []placeholder{
			{start: 11, end: 26, scheme: "keyring", path: "user"},
			{start: 27, end: 42, scheme: "keyring", path: "pass"},
		},
	},
	{
		name: "escape dollar sign",
		in:   "postgres://alice:has$$dollar@db/sakila",
		want: nil,
	},
	{
		name:    "unclosed placeholder",
		in:      "postgres://alice:${keyring:foo@db",
		wantErr: "unclosed",
	},
	{
		name:    "empty path",
		in:      "${keyring:}",
		wantErr: "empty path",
	},
	{
		name:    "empty scheme",
		in:      "${:foo}",
		wantErr: "empty scheme",
	},
	{
		name:    "invalid scheme chars",
		in:      "${Keyring:foo}",
		wantErr: "invalid scheme",
	},
	{
		name:    "no colon",
		in:      "${keyring}",
		wantErr: "missing ':' separator",
	},
	{
		name:    "whitespace in placeholder",
		in:      "${ keyring:foo }",
		wantErr: "invalid scheme",
	},
	{
		name: "path with slashes, colons, at-signs",
		in:   "${keyring:@grp/sub/name}",
		want: []placeholder{{
			start: 0, end: 24, scheme: "keyring", path: "@grp/sub/name",
		}},
	},
	{
		// gh #787: a path containing '}' truncates at the first '}',
		// leaving "rets/pw}" as literal text. The stray '}' must be a
		// parse error, not a silent misparse.
		name:    "truncated path with unbalanced brace",
		in:      "postgres://alice:${file:/run/sec}rets/pw}@db/sakila",
		wantErr: "unbalanced '}' at offset 40",
	},
	{
		// gh #787 regression guard: a '}' immediately following a
		// placeholder is literal text and must keep parsing as today.
		name: "placeholder then literal close brace",
		in:   "${env:X}}",
		want: []placeholder{{
			start: 0, end: 8, scheme: "env", path: "X",
		}},
	},
	{
		name: "placeholder then run of literal close braces",
		in:   "${env:X}}}",
		want: []placeholder{{
			start: 0, end: 8, scheme: "env", path: "X",
		}},
	},
	{
		name: "balanced braces after placeholder",
		in:   "${env:X}-{a}-b",
		want: []placeholder{{
			start: 0, end: 8, scheme: "env", path: "X",
		}},
	},
	{
		name: "placeholder wrapped in literal braces",
		in:   "{${env:X}}",
		want: []placeholder{{
			start: 1, end: 9, scheme: "env", path: "X",
		}},
	},
	{
		name:    "unbalanced brace between placeholders",
		in:      "${env:A}x}${env:B}",
		wantErr: "unbalanced '}' at offset 9",
	},
	{
		// A '}' before the first placeholder cannot be a truncation
		// artifact: it stays literal.
		name: "brace before first placeholder is literal",
		in:   "we}ird-${env:X}",
		want: []placeholder{{
			start: 7, end: 15, scheme: "env", path: "X",
		}},
	},
	{
		// With no placeholders at all, braces are always literal.
		name: "literal braces without placeholders",
		in:   "postgres://alice:hu}nter2@db/sakila",
		want: nil,
	},
}

func TestFindPlaceholders(t *testing.T) {
	for _, tc := range findPlaceholdersTests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := findPlaceholders(tc.in)
			if tc.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// placeholderSeeds returns the inputs of this package's placeholder
// tests, for use as fuzz seeds.
func placeholderSeeds() []string {
	seeds := []string{
		"p$ss", "p$$wd", "p$$$wd", "pass$", "$${env:HOME}",
		"postgres://${keyring:user}:${keyring:pass}@${env:HOST}:${env:PORT}/db?sslpassword=${env:X}",
	}
	for _, tc := range findPlaceholdersTests {
		seeds = append(seeds, tc.in)
	}
	return seeds
}

// FuzzPlaceholders checks the ${scheme:path} placeholder parser on
// arbitrary input: findPlaceholders, ExtractRefs and ReplaceRefs agree
// on what they find, each placeholder's offsets point at well-formed
// placeholder text, and Escape always yields a string that parses with
// no placeholders and unescapes back to the input.
func FuzzPlaceholders(f *testing.F) {
	for _, seed := range placeholderSeeds() {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, s string) {
		esc := Escape(s)
		require.Equal(t, s, Unescape(esc))
		escRefs, err := ExtractRefs(esc)
		require.NoError(t, err)
		require.Empty(t, escRefs)

		phs, err := findPlaceholders(s)
		refs, refsErr := ExtractRefs(s)
		var replaced []Ref
		identity, replErr := ReplaceRefs(s, func(i int, ref Ref) string {
			require.Equal(t, len(replaced), i, "ReplaceRefs must visit refs in order")
			replaced = append(replaced, ref)
			return "${" + ref.Scheme + ":" + ref.Path + "}"
		})
		if err != nil {
			require.Error(t, refsErr)
			require.Error(t, replErr)
			return
		}
		require.NoError(t, refsErr)
		require.NoError(t, replErr)
		require.Len(t, refs, len(phs))
		require.Equal(t, refs, replaced)
		require.Equal(t, s, identity, "replacing each ref with its own text must change nothing")

		prevEnd := 0
		for i, p := range phs {
			require.GreaterOrEqual(t, p.start, prevEnd, "placeholders must not overlap")
			require.Less(t, p.start, p.end)
			require.LessOrEqual(t, p.end, len(s))
			require.Equal(t, "${"+p.scheme+":"+p.path+"}", s[p.start:p.end])
			require.NoError(t, validateScheme(p.scheme))
			require.NotEmpty(t, p.path)
			require.Equal(t, Ref{Scheme: p.scheme, Path: p.path}, refs[i])
			prevEnd = p.end
		}
	})
}

// constResolver resolves every path to the same value.
type constResolver string

func (r constResolver) Resolve(context.Context, string) (string, error) {
	return string(r), nil
}

// FuzzExpand checks Registry.Expand with a resolver that always
// succeeds. Expand must not panic, must fail exactly when the template
// doesn't parse, and must only unescape "$$" in a template without
// placeholders. When the template is a URL with a single placeholder as
// its whole username or password, the resolved value must come back
// intact from the expanded URL, whatever characters it contains: that
// is the point of Expand's userinfo encoding.
func FuzzExpand(f *testing.F) {
	for _, seed := range placeholderSeeds() {
		f.Add(seed, "p@ss:w/rd?#%$ 1")
	}

	f.Fuzz(func(t *testing.T, template, value string) {
		phs, parseErr := findPlaceholders(template)

		reg := NewRegistry()
		for _, p := range phs {
			reg.Register(p.scheme, constResolver(value))
		}

		got, err := reg.Expand(context.Background(), template)
		if parseErr != nil {
			require.Error(t, err)
			return
		}
		require.NoError(t, err)

		if len(phs) == 0 {
			require.Equal(t, Unescape(template), got)
			return
		}

		if len(phs) != 1 || strings.Contains(template, "$$") {
			return
		}

		sentinel := fmt.Sprintf(userinfoSentinelFmt, 0)
		u, err := url.Parse(template[:phs[0].start] + sentinel + template[phs[0].end:])
		if err != nil || u.User == nil {
			return
		}
		pass, hasPass := u.User.Password()
		isUser := u.User.Username() == sentinel
		isPass := hasPass && pass == sentinel
		if !isUser && !isPass {
			return
		}

		u2, err := url.Parse(got)
		require.NoError(t, err)
		require.NotNil(t, u2.User)
		if isUser {
			require.Equal(t, value, u2.User.Username())
		}
		if isPass {
			gotPass, _ := u2.User.Password()
			require.Equal(t, value, gotPass)
		}
	})
}

func TestPlaceholderErrorsOmitSourceText(t *testing.T) {
	for _, tc := range []struct {
		input, reason string
	}{
		{"${refcanary}", "missing ':' separator"},
		{"${Refcanary:path}", "invalid scheme"},
		{"${refcanary!:path}", "invalid scheme"},
		{"${:refcanary}", "empty scheme"},
		{"${refcanary:}", "empty path"},
		{"${env:refcanary}tail}", "unbalanced '}'"},
		{"${env:refcanary", "unclosed"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, err := ExtractRefs(tc.input)
			require.ErrorContains(t, err, tc.reason)
			require.ErrorContains(t, err, "offset")
			require.NotContains(t, strings.ToLower(err.Error()), "refcanary")
			require.NotContains(t, strings.ToLower(fmt.Sprintf("%+v", err)), "refcanary")
		})
	}
}
