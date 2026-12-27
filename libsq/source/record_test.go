package source_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

func TestEncodeDirectly_Error(t *testing.T) {
	src := &source.Source{Handle: "@a", Type: drivertype.Pg, Location: "postgres://u:hunter2@h/d"}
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
	require.Equal(t, drivertype.Pg, srcs[0].Type)
	require.Equal(t, "postgres://u@h/d", srcs[0].Location)
	require.Equal(t, drivertype.None, srcs[1].Type)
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
		wantYAML = "active.source: \"\"\nactive.group: \"\"\nscratch: \"\"\nsources: []\n"
		prefix   = `{"active.source":"","active.group":"","scratch":"","sources":`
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
