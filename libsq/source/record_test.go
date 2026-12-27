package source_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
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

// persistedFields returns the name and tag of each exported field of T, in
// order, leaving out the fields that aren't encoded.
func persistedFields[T any]() []string {
	var fields []string
	typ := reflect.TypeFor[T]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() || f.Tag.Get("json") == "-" || f.Tag.Get("yaml") == "-" {
			continue
		}
		fields = append(fields, f.Name+" "+string(f.Tag))
	}
	return fields
}

// TestRecord_Fields fails if a field is added to Source or Group but not to its
// record, or the other way round, or if a field of Record has no name to be
// encoded with. Source has no tags, because it's never encoded. The one field
// that only Record has is Type: a Source holds its type in its Location.
func TestRecord_Fields(t *testing.T) {
	src, rec := reflect.TypeFor[source.Source](), reflect.TypeFor[source.Record]()
	var srcNames, recNames []string
	for i := range src.NumField() {
		srcNames = append(srcNames, src.Field(i).Name)
	}
	for i := range rec.NumField() {
		f := rec.Field(i)
		require.NotEmpty(t, f.Tag.Get("json"), f.Name)
		require.Equal(t, f.Tag.Get("json"), f.Tag.Get("yaml"), f.Name)
		if f.Name != "Type" {
			recNames = append(recNames, f.Name)
		}
	}
	require.Equal(t, srcNames, recNames)
	_, ok := rec.FieldByName("Type")
	require.True(t, ok)

	require.Equal(t, persistedFields[source.Group](), persistedFields[source.GroupRecord]())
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

func TestRecord_LogValue_String(t *testing.T) {
	var nilRec *source.Record
	require.Equal(t, "<nil>", nilRec.String())
	require.True(t, nilRec.LogValue().Equal(slog.Value{}))

	src := &source.Source{
		Handle:   "@a",
		Location: location.Parse(drivertype.Pg, "postgres://u:hunter2@h/d"),
		Catalog:  "cat",
		Schema:   "sch",
	}
	rec := src.Record(location.Loc.Reveal)

	const want = "@a|postgres|postgres://u:xxxxx@h/d"
	require.Equal(t, want, rec.String())
	for _, verb := range []string{"%s", "%v", "%+v"} {
		require.Equal(t, want, fmt.Sprintf(verb, rec), verb)
	}

	require.True(t, rec.LogValue().Equal(src.LogValue()))

	buf := &bytes.Buffer{}
	slog.New(slog.NewJSONHandler(buf, nil)).Info("msg", "src", rec)
	require.Contains(t, buf.String(), "postgres://u:xxxxx@h/d")
	require.NotContains(t, buf.String(), "hunter2")
}
