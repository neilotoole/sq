package source_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

func TestEncodeDirectly_Error(t *testing.T) {
	src := &source.Source{
		Handle: "@a", Location: location.Parse(drivertype.Pg, "postgres://u:hunter2@h/d"),
	}
	coll := &source.Collection{}
	require.NoError(t, coll.Add(src))
	group := &source.Group{Sources: []*source.Source{src}}
	vals := []any{
		src, *src, coll, group, *group, group.Sources,
		&source.Collection{}, &source.Group{}, &source.Group{Sources: []*source.Source{nil}},
	}
	for _, v := range vals {
		_, err := json.Marshal(v)
		require.Error(t, err)
		_, err = ioz.MarshalYAML(v)
		require.Error(t, err)
	}
}

func TestCollection_Decode(t *testing.T) {
	const in = `active.source: "@a"
sources:
- location: postgres://u@h/d
  handle: "@a"
  unknown: 1
  driver: postgres
- null
- handle: "@b"
  location: /data/b.csv
`
	coll := &source.Collection{}
	require.NoError(t, ioz.UnmarshallYAML([]byte(in), coll))
	srcs := coll.Sources()
	require.Len(t, srcs, 2)
	require.Equal(t, drivertype.Pg, srcs[0].Type())
	require.Equal(t, "postgres://u@h/d", srcs[0].Location.Reveal())
	require.Equal(t, drivertype.None, srcs[1].Type())
}

// TestCollection_Decode_Populated checks that decoding into a collection that
// already has data changes only what the input has, as encoding/json does.
func TestCollection_Decode_Populated(t *testing.T) {
	testCases := []struct {
		in          string
		wantActive  string
		wantGroup   string
		wantHandles []string
	}{
		{in: `{}`, wantActive: "@a", wantGroup: "g", wantHandles: []string{"@a", "@g/b"}},
		{in: `null`, wantActive: "@a", wantGroup: "g", wantHandles: []string{"@a", "@g/b"}},
		{in: `{"active.group": "/"}`, wantActive: "@a", wantGroup: "/", wantHandles: []string{"@a", "@g/b"}},
		{in: `{"active.source": "@g/b"}`, wantActive: "@g/b", wantGroup: "g", wantHandles: []string{"@a", "@g/b"}},
		{in: `{"sources": null}`, wantActive: "@a", wantGroup: "g", wantHandles: []string{"@a", "@g/b"}},
		{in: `{"sources": []}`, wantActive: "@a", wantGroup: "g", wantHandles: []string{}},
		{
			in:         `{"sources": [{"handle": "@c", "driver": "csv", "location": "/c.csv"}, null]}`,
			wantActive: "@a", wantGroup: "g", wantHandles: []string{"@c"},
		},
	}

	// All of these except a bare null are also YAML that decodes to a mapping.
	decoders := map[string]func(data []byte, v any) error{"json": json.Unmarshal, "yaml": ioz.UnmarshallYAML}
	for name, decode := range decoders {
		for _, tc := range testCases {
			if name == "yaml" && tc.in == "null" {
				continue
			}
			t.Run(name+"/"+tc.in, func(t *testing.T) {
				coll := &source.Collection{}
				require.NoError(t, decode([]byte(`{"active.source": "@a", "active.group": "g", "sources": [
{"handle": "@a", "driver": "postgres", "location": "postgres://u@h/d"},
{"handle": "@g/b", "driver": "csv", "location": "/b.csv"}]}`), coll))
				before := coll.Sources()
				require.Len(t, before, 2)

				require.NoError(t, decode([]byte(tc.in), coll))
				rec := coll.Record(location.Loc.Reveal)
				require.Equal(t, tc.wantActive, rec.ActiveSrc)
				require.Equal(t, tc.wantGroup, rec.ActiveGroup)
				handles := []string{}
				for _, src := range coll.Sources() {
					handles = append(handles, src.Handle)
				}
				require.Equal(t, tc.wantHandles, handles)
				if len(handles) == 2 {
					require.Same(t, before[0], coll.Sources()[0])
				}
			})
		}
	}
}

// requireEncodes requires that v encodes as wantJSON and wantYAML.
func requireEncodes(t *testing.T, v any, wantJSON, wantYAML string) {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	require.Equal(t, wantJSON, string(b))
	b, err = ioz.MarshalYAML(v)
	require.NoError(t, err)
	require.Equal(t, wantYAML, string(b))
}

func TestCollectionRecord_Empty(t *testing.T) {
	const (
		wantYAML = "active.source: \"\"\nactive.group: \"\"\nsources: []\n"
		prefix   = `{"active.source":"","active.group":"","sources":`
	)

	// A new collection has a nil slice.
	requireEncodes(t, (&source.Collection{}).Record(location.Loc.Reveal), prefix+"null}", wantYAML)

	// A decoded collection, and a clone, have an empty slice.
	decoded := &source.Collection{}
	require.NoError(t, ioz.UnmarshallYAML([]byte("{}"), decoded))
	requireEncodes(t, decoded.Record(location.Loc.Reveal), prefix+"[]}", wantYAML)
	requireEncodes(t, (&source.Collection{}).Clone().Record(location.Loc.Reveal), prefix+"[]}", wantYAML)

	requireEncodes(t, (*source.Collection)(nil).Record(location.Loc.Reveal), "null", "null\n")
}

func TestGroupRecord_Empty(t *testing.T) {
	const (
		wantJSON = `{"name":"","active":false}`
		wantYAML = "name: \"\"\nactive: false\n"
	)
	requireEncodes(t, (&source.Group{}).Record(location.Loc.Reveal), wantJSON, wantYAML)
	empty := &source.Group{Sources: []*source.Source{}, Groups: []*source.Group{}}
	requireEncodes(t, empty.Record(location.Loc.Reveal), wantJSON, wantYAML)
	// The record keeps nil and empty slices apart.
	require.Nil(t, (&source.Group{}).Record(location.Loc.Reveal).Sources)
	require.Nil(t, (&source.Group{}).Record(location.Loc.Reveal).Groups)
	require.NotNil(t, empty.Record(location.Loc.Reveal).Sources)
	require.NotNil(t, empty.Record(location.Loc.Reveal).Groups)
	requireEncodes(t, (*source.Group)(nil).Record(location.Loc.Reveal), "null", "null\n")
}

// requireRecordFields fails if the names of T's fields, in order, aren't those of
// its record type R, other than recordOnly, or if a field of R has no name to be
// encoded with.
func requireRecordFields[T, R any](t *testing.T, recordOnly ...string) {
	t.Helper()
	typ, rec := reflect.TypeFor[T](), reflect.TypeFor[R]()
	var want, got []string
	for i := range typ.NumField() {
		want = append(want, typ.Field(i).Name)
	}
	for i := range rec.NumField() {
		f := rec.Field(i)
		require.NotEmpty(t, f.Tag.Get("json"), "%s.%s", rec, f.Name)
		require.Equal(t, f.Tag.Get("json"), f.Tag.Get("yaml"), "%s.%s", rec, f.Name)
		if !slices.Contains(recordOnly, f.Name) {
			got = append(got, f.Name)
		}
	}
	require.Equal(t, want, got)
	for _, name := range recordOnly {
		_, ok := rec.FieldByName(name)
		require.True(t, ok, "%s.%s", rec, name)
	}
}

// TestRecord_Fields fails if a field is added to Source or Group but not to its
// record, or the other way round. Source and Group have no tags, because they're
// never encoded. The one field that only Record has is Type: a Source holds its
// type in its Location.
func TestRecord_Fields(t *testing.T) {
	requireRecordFields[source.Source, source.Record](t, "Type")
	requireRecordFields[source.Group, source.GroupRecord](t)
}

// TestSource_Record_RoundTrip fails if a field of Source is lost on the way
// through a Record.
func TestSource_Record_RoundTrip(t *testing.T) {
	src := &source.Source{}
	val := reflect.ValueOf(src).Elem()
	for i := range val.NumField() {
		f := val.Type().Field(i)
		if f.Type == reflect.TypeFor[location.Loc]() {
			// The location holds the type, which the record has as a field.
			src.Location = location.Parse(drivertype.Type("x_type"), "x_"+f.Name)
			continue
		}

		switch field := val.Field(i); field.Kind() { //nolint:exhaustive // Other kinds fail.
		case reflect.String:
			field.SetString("x_" + f.Name)
		case reflect.Map:
			m := reflect.MakeMap(field.Type())
			m.SetMapIndex(reflect.ValueOf("x_key"), reflect.ValueOf("x_value"))
			field.Set(m)
		default:
			require.Failf(t, "unhandled field", "set a non-zero value for %s, of kind %s", f.Name, field.Kind())
		}
		require.False(t, val.Field(i).IsZero(), f.Name)
	}

	require.Equal(t, src, src.Record(location.Loc.Reveal).Source())
}

// TestSource_Record_Driver checks that a record's driver and location survive
// the trip through a Source, as sq.yml needs, also if the location is empty or
// sq doesn't know the driver.
func TestSource_Record_Driver(t *testing.T) {
	for _, rec := range []*source.Record{
		{Handle: "@a", Type: drivertype.Pg},
		{Handle: "@a", Type: "no_such_driver", Location: "x"},
		{Handle: "@a", Location: "x"},
		{Handle: "@a"},
	} {
		src := rec.Source()
		require.Equal(t, rec.Type, src.Type())
		require.Equal(t, rec, src.Clone().Record(location.Loc.Reveal))
	}
}

// TestRecord_LogValue_String checks that printing or logging a record, or a
// pointer to one, shows no password, even one that looks like a placeholder.
func TestRecord_LogValue_String(t *testing.T) {
	var nilRec *source.Record
	require.Equal(t, "<nil>", fmt.Sprint(nilRec))

	testCases := []struct {
		loc  location.Loc
		want string
	}{
		{
			loc:  location.Parse(drivertype.Pg, "postgres://u:hunter2@h/d"),
			want: "postgres://u:xxxxx@h/d",
		},
		{
			loc:  location.ParseLiteral(drivertype.Pg, "postgres://u@h/d?password=${a:hunter2}"),
			want: "postgres://u@h/d?password=xxxxx",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.want, func(t *testing.T) {
			src := &source.Source{Handle: "@a", Location: tc.loc, Catalog: "cat", Schema: "sch"}
			rec := src.Record(location.Loc.Reveal)

			want := "@a|postgres|" + tc.want
			require.Equal(t, want, rec.String())
			require.True(t, rec.LogValue().Equal(src.LogValue()))
			for _, v := range []any{rec, *rec} {
				for _, verb := range []string{"%s", "%v", "%+v"} {
					require.Equal(t, want, fmt.Sprintf(verb, v), verb)
				}

				buf := &bytes.Buffer{}
				slog.New(slog.NewJSONHandler(buf, nil)).Info("msg", "src", v)
				require.Contains(t, buf.String(), tc.want)
				require.NotContains(t, buf.String(), "hunter2")
			}
		})
	}
}
