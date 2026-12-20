package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/internal/outputschema"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestJSONSchemaInspectExamples(t *testing.T) {
	// Preserve the writer's field order, including the overview projection.
	for _, mode := range []string{"source", "overview", "table"} {
		t.Run(mode, func(t *testing.T) {
			c := inspectContract(t, mode)
			data, err := c.Schema("dev", io.Discard)
			require.NoError(t, err)
			var doc struct{ Examples []json.RawMessage }
			require.NoError(t, json.Unmarshal(data, &doc))
			require.Len(t, doc.Examples, 1)

			var want, got bytes.Buffer
			pr := output.NewPrinting()
			pr.EnableColor(false)
			pr.Compact = true
			w := jsonw.NewMetadataWriter(&want, pr)
			if mode == "table" {
				require.NoError(t, w.TableMetadata(sakilaActor()))
			} else {
				require.NoError(t, w.SourceMetadata(sakilaSource(), mode == "source"))
			}
			require.NoError(t, json.Compact(&got, doc.Examples[0]))
			require.Equal(t, want.String(), got.String()+"\n")
		})
	}
}

func TestJSONSchemaModelExamples(t *testing.T) {
	// One model can be a definition in one command and a root in another.
	// Attaching a root example must not copy that entire table into $defs.
	for _, mode := range []string{"source", "table"} {
		c := inspectContract(t, mode)
		data, err := c.Schema("dev", io.Discard)
		require.NoError(t, err)
		var doc struct {
			Defs map[string]struct {
				Examples   []json.RawMessage
				Properties map[string]struct{ Examples []any }
			} `json:"$defs"`
		}
		require.NoError(t, json.Unmarshal(data, &doc))
		require.Empty(t, doc.Defs["Table"].Examples)
		col := doc.Defs["Column"]
		require.NotEmpty(t, col.Examples)
		require.Equal(t, []any{float64(1), float64(2)}, col.Properties["position"].Examples)
		require.NotEmpty(t, doc.Defs["ForeignKeyGroup"].Examples)
		require.NotEmpty(t, doc.Defs["Index"].Examples)
		require.Contains(t, col.Properties["base_type"].Examples, "integer")
		require.Contains(t, col.Properties["column_type"].Examples, "character varying(45)")
		require.NotEmpty(t, doc.Defs["ForeignKey"].Examples)
	}
}

func TestJSONSchemaInvalidExamples(t *testing.T) {
	c := inspectContract(t, "overview")
	c.Root = c.Root.WithPropertyExamples(outputschema.PropertyExamples{"tables": {[]metadata.Table{}}})
	_, err := c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, `unknown example property "tables"`)

	c.Root = c.Root.WithPropertyExamples(outputschema.PropertyExamples{"handle": {}})
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "empty examples")

	c.Root = c.Root.WithPropertyExamples(nil).WithExamples(metadataExample(func(output.MetadataWriter) error {
		return errz.New("cannot write example")
	}))
	_, err = c.Schema("dev", io.Discard)
	require.ErrorContains(t, err, "cannot write example")
}
