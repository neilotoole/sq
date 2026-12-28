package config_test

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
)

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

// TestRecord_Fields fails if a field is added to Config but not to Record.
// Config is decoded directly, but saved through its Record, so such a field
// would load, and then be lost on the next save.
func TestRecord_Fields(t *testing.T) {
	require.Equal(t, persistedFields[config.Config](), persistedFields[config.Record]())
}
