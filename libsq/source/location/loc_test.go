package location_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
)

func TestLoc_NeverShowsSecret(t *testing.T) {
	loc := location.Parse(drivertype.Pg, "postgres://alice:hunter2@db/sakila")
	type hidden struct{ loc location.Loc }
	vals := []any{
		loc, &loc,
		hidden{loc},
		&hidden{loc},
		[]location.Loc{loc},
		map[string]*hidden{"k": {loc}},
		struct{ Loc location.Loc }{loc},
		errz.Errorf("open %v: %s: %q", loc, loc, loc),
	}
	for _, val := range vals {
		for _, flags := range []string{"", "+", "#", "+#", " ", "-9", "0"} {
			for _, verb := range "vTtbcdoOqxXUeEfFgGspwzZ" {
				got := fmt.Sprintf("%"+flags+string(verb), val)
				require.NotContains(t, got, "hunter2")
				require.NotContains(t, strings.ToLower(got), hex.EncodeToString([]byte("hunter2")))
			}
		}
		buf := &bytes.Buffer{}
		slog.New(slog.NewJSONHandler(buf, nil)).Info("m", "v", val)
		slog.New(slog.NewTextHandler(buf, nil)).Info("m", "v", val)
		require.NotContains(t, buf.String(), "hunter2")
	}
}

func TestLoc_Marshal(t *testing.T) {
	loc := location.Parse(drivertype.Pg, "postgres://alice:hunter2@db/sakila")
	for _, l := range []location.Loc{loc, {}} {
		_, err := json.Marshal(l)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "hunter2")
		_, err = ioz.MarshalYAML(l)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "hunter2")
	}
	b, err := json.Marshal(loc.MarshalAs(loc.Display()))
	require.NoError(t, err)
	require.Equal(t, `"postgres://alice:xxxxx@db/sakila"`, string(b))

	b, err = ioz.MarshalYAML(loc.MarshalAs(loc.Display()))
	require.NoError(t, err)
	require.Contains(t, string(b), "postgres://alice:xxxxx@db/sakila")

	// An empty string can be chosen too.
	for _, l := range []location.Loc{loc.MarshalAs(""), location.Loc{}.MarshalAs("")} {
		b, err = json.Marshal(l)
		require.NoError(t, err)
		require.Equal(t, `""`, string(b))
	}

	// A change to the Loc drops the chosen text.
	marshalable := loc.MarshalAs(loc.Display())
	for _, l := range []location.Loc{
		marshalable.WithText("/a.csv"), marshalable.WithType(drivertype.MySQL),
	} {
		_, err = l.MarshalText()
		require.Error(t, err)
	}
	// MarshalAs returns a copy.
	_, err = loc.MarshalText()
	require.Error(t, err)
}

// TestLoc_Omit checks that omitempty and omitzero leave out only a Loc that has
// nothing to encode. goccy, which writes sq.yml, would otherwise drop every Loc,
// because it sees no exported field.
func TestLoc_Omit(t *testing.T) {
	type omitEmpty struct {
		Loc location.Loc `json:"loc,omitempty" yaml:"loc,omitempty"`
	}
	type omitZero struct {
		Loc location.Loc `json:"loc,omitzero" yaml:"loc,omitzero"` //nolint:revive // goccy knows omitzero.
	}

	loc := location.Parse(drivertype.Pg, "postgres://alice:hunter2@db/sakila")
	chosen := loc.MarshalAs(loc.Display())
	require.False(t, loc.IsZero())
	require.False(t, location.Loc{}.MarshalAs("").IsZero())
	require.True(t, location.Loc{}.IsZero())

	encoders := map[string]func(any) ([]byte, error){"json": json.Marshal, "yaml": ioz.MarshalYAML}
	for name, marshal := range encoders {
		for _, val := range []any{omitEmpty{loc}, omitZero{loc}} {
			b, err := marshal(val)
			require.Error(t, err, "%s: %T: %s", name, val, b)
		}
		for _, val := range []any{omitEmpty{chosen}, omitZero{chosen}} {
			b, err := marshal(val)
			require.NoError(t, err, "%s: %T", name, val)
			require.Contains(t, string(b), "postgres://alice:xxxxx@db/sakila", "%s: %T", name, val)
		}
	}

	for _, val := range []any{omitEmpty{}, omitZero{}} {
		b, err := ioz.MarshalYAML(val)
		require.NoError(t, err, "%T", val)
		require.Equal(t, "{}\n", string(b), "%T", val)
	}
	b, err := json.Marshal(omitZero{})
	require.NoError(t, err)
	require.Equal(t, "{}", string(b))
	// encoding/json's omitempty never leaves out a struct, so the zero Loc is
	// encoded, which fails.
	_, err = json.Marshal(omitEmpty{})
	require.Error(t, err)
}

func TestLoc_Stripped_Resolved(t *testing.T) {
	for text, want := range map[string]string{
		"postgres://alice:${a:b}@db/sakila":                          "postgres://alice@db/sakila",
		"postgres://alice:hunter2@db/sakila":                         "postgres://alice@db/sakila",
		"postgres://alice@db/sakila?password=${a:b}&sslmode=require": "postgres://alice@db/sakila?password=&sslmode=require",
		"/data/${a:b}$$.csv":                                         "/data/${a:b}$$.csv",
	} {
		require.Equal(t, want, location.ParseLiteral(drivertype.Pg, text).Stripped(), text)
	}
}

func TestLoc_Equal(t *testing.T) {
	a, b := location.Parse(drivertype.Pg, "x"), location.Parse(drivertype.Pg, "x")
	require.False(t, reflect.TypeFor[location.Loc]().Comparable()) // == would compare pointers
	require.True(t, a.Equal(b))
	require.Equal(t, a, b) // tests compare sources with require.Equal
	require.False(t, a.Equal(location.Parse(drivertype.Pg, "y")))
	require.True(t, location.Loc{}.Equal(location.Parse(drivertype.Pg, "")))

	// Only the text counts.
	require.True(t, a.Equal(location.ParseLiteral(drivertype.CSV, "x").MarshalAs("y")))
	// A Loc with no contents is the zero Loc, however it was made.
	require.Equal(t, location.Loc{}, location.Parse(drivertype.None, ""))
	require.Equal(t, location.Loc{}, a.WithText("").WithType(drivertype.None))
}

func TestLoc_Zero(t *testing.T) {
	var loc location.Loc
	require.Equal(t, drivertype.None, loc.Type())
	require.False(t, loc.Resolved())
	require.True(t, loc.Empty())
	require.True(t, loc.Equal(location.Loc{}))
	require.False(t, loc.Ambiguous())
	require.Empty(t, loc.Reveal())
	require.Empty(t, loc.String())
	require.Empty(t, loc.Display())
	require.Empty(t, loc.Stripped())
	require.Empty(t, loc.Scheme())
	require.Equal(t, location.Short(""), loc.Short())
	require.Equal(t, location.TypeOf(""), loc.Kind())
	require.Empty(t, loc.LogValue().String())
	require.Empty(t, fmt.Sprint(loc))
	refs, err := loc.Refs()
	require.NoError(t, err)
	require.Empty(t, refs)
	_, err = loc.Filename()
	require.NoError(t, err)
	_, err = loc.MarshalText()
	require.Error(t, err)
	require.Equal(t, drivertype.Pg, loc.WithType(drivertype.Pg).Type())
	require.Equal(t, "x", loc.WithText("x").Reveal())
}

func TestLoc_Empty(t *testing.T) {
	require.True(t, location.Parse(drivertype.CSV, " \t\n").Empty())
	require.False(t, location.Parse(drivertype.CSV, " x ").Empty())
}

func TestLoc_Format(t *testing.T) {
	loc := location.Parse(drivertype.Pg, "postgres://alice:hunter2@db/sakila")
	safe := loc.String()
	require.Equal(t, "postgres://alice:xxxxx@db/sakila", safe)
	require.Equal(t, safe, loc.LogValue().String())
	require.Equal(t, safe, fmt.Sprintf("%s", loc))
	require.Equal(t, safe, fmt.Sprintf("%v", loc))
	require.Equal(t, safe, fmt.Sprintf("%+v", loc))
	require.Equal(t, strconv.Quote(safe), fmt.Sprintf("%#v", loc))
	require.Equal(t, strconv.Quote(safe), fmt.Sprintf("%q", loc))
	require.Equal(t, fmt.Sprintf("%-40s|", safe), fmt.Sprintf("%-40s|", loc))
	require.Equal(t, fmt.Sprintf("%.8s", safe), fmt.Sprintf("%.8s", loc))
	require.Equal(t, fmt.Sprintf("%x", safe), fmt.Sprintf("%x", loc))
	require.Equal(t, "%!d(string="+safe+")", fmt.Sprintf("%d", loc))
}

func TestLoc_MatchesFunctions(t *testing.T) {
	for _, c := range loccorpus.Cases() {
		for _, resolved := range []bool{false, true} {
			loc := location.Parse(c.Type, c.Location)
			if resolved {
				loc = location.ParseLiteral(c.Type, c.Location)
			}
			msg := []any{"case %s, resolved %v", c.Name, resolved}

			require.Equal(t, c.Type, loc.Type(), msg...)
			require.Equal(t, resolved, loc.Resolved(), msg...)
			require.Equal(t, c.Location, loc.Reveal(), msg...)
			require.Equal(t, strings.TrimSpace(c.Location) == "", loc.Empty(), msg...)
			require.Equal(t, location.TypeOf(c.Location), loc.Kind(), msg...)
			require.Equal(t, location.Scheme(c.Location), loc.Scheme(), msg...)
			require.Equal(t, location.HasAmbiguousUserinfo(c.Location), loc.Ambiguous(), msg...)
			require.Equal(t, location.RedactForDiagnostics(c.Location, resolved), loc.String(), msg...)
			require.Equal(t, location.ShortForDriver(c.Location, c.Type, resolved), loc.Short(), msg...)

			display := location.Redact(c.Location)
			if resolved {
				display = location.RedactLiteral(c.Location)
			}
			require.Equal(t, display, loc.Display(), msg...)

			if !resolved {
				require.Equal(t, location.StripSecrets(c.Location), loc.Stripped(), msg...)
			}

			wantName, wantErr := location.Filename(c.Location)
			name, err := loc.Filename()
			require.Equal(t, wantName, name, msg...)
			require.Equal(t, wantErr == nil, err == nil, msg...)

			refs, err := loc.Refs()
			if resolved {
				require.NoError(t, err, msg...)
				require.Empty(t, refs, msg...)
				continue
			}
			wantRefs, wantErr := secret.ExtractRefs(c.Location)
			require.Equal(t, wantRefs, refs, msg...)
			require.Equal(t, wantErr == nil, err == nil, msg...)
		}
	}
}

func TestLoc_ResolvedStaysResolved(t *testing.T) {
	loc := location.ParseLiteral(drivertype.CSV, "/data/${a:b}$$.csv").WithType(drivertype.TSV)
	require.True(t, loc.Resolved())
	require.Equal(t, drivertype.TSV, loc.Type())
	require.Equal(t, "/data/${a:b}$$.csv", loc.Reveal())
	refs, err := loc.Refs()
	require.NoError(t, err)
	require.Empty(t, refs)

	loc = loc.WithText("/tmp/$$x.csv")
	require.True(t, loc.Resolved())
	require.Equal(t, drivertype.TSV, loc.Type())
	require.False(t, location.Parse(drivertype.CSV, "/a.csv").WithText("/b.csv").Resolved())
}

func TestLoc_ResolvedPasswordLikePlaceholder(t *testing.T) {
	for _, text := range []string{
		"postgres://alice:${a:b}@db/sakila", "postgres://alice@db/sakila?password=${a:b}",
	} {
		loc := location.ParseLiteral(drivertype.Pg, text)
		for _, got := range []string{loc.String(), loc.Display(), loc.Short(), loc.Stripped()} {
			require.NotContains(t, got, "a:b")
		}
	}
}

func TestLoc_Filename_ErrorOmitsSecret(t *testing.T) {
	// Redact would keep this password, which is literal in resolved text.
	_, resolvedErr := location.ParseLiteral(drivertype.Pg, "postgres://alice:${a:b}@db/sakila").Filename()
	require.Error(t, resolvedErr)
	require.NotContains(t, fmt.Sprintf("%+v", resolvedErr), "a:b")

	const text = "postgres://alice:hunter2@db/sakila"
	_, err := location.Parse(drivertype.Pg, text).Filename()
	require.Error(t, err)
	require.NotContains(t, fmt.Sprintf("%+v", err), "hunter2")

	_, err = location.Filename(text)
	require.Error(t, err)
	require.NotContains(t, fmt.Sprintf("%+v", err), "hunter2")
}
