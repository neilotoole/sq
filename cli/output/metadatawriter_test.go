package output_test

import (
	"bytes"
	"encoding/json"
	"testing"

	yaml "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestEmptyMetadata(t *testing.T) {
	for _, format := range []string{"json", "yaml"} {
		for _, tc := range []struct {
			name  string
			want  string
			write func(output.MetadataWriter) error
		}{
			{"nil properties", "{}", func(w output.MetadataWriter) error { return w.DBProperties(nil) }},
			{"empty properties", "{}", func(w output.MetadataWriter) error { return w.DBProperties(map[string]any{}) }},
			{"nil catalogs", "[]", func(w output.MetadataWriter) error { return w.Catalogs("", nil) }},
			{"empty catalogs", "[]", func(w output.MetadataWriter) error { return w.Catalogs("", []string{}) }},
			{"nil schemata", "[]", func(w output.MetadataWriter) error { return w.Schemata("", nil) }},
			{"empty schemata", "[]", func(w output.MetadataWriter) error { return w.Schemata("", []*metadata.Schema{}) }},
		} {
			t.Run(format+"/"+tc.name, func(t *testing.T) {
				var buf bytes.Buffer
				pr := output.NewPrinting()
				pr.EnableColor(false)
				w := jsonw.NewMetadataWriter(&buf, pr)
				if format == "yaml" {
					w = yamlw.NewMetadataWriter(&buf, pr)
				}
				require.NoError(t, tc.write(w))
				require.Equal(t, tc.want, string(bytes.TrimSpace(buf.Bytes())))
			})
		}
	}
}

func TestMetadataArrays(t *testing.T) {
	for _, format := range []string{"json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			var buf bytes.Buffer
			pr := output.NewPrinting()
			pr.EnableColor(false)
			w := jsonw.NewMetadataWriter(&buf, pr)
			decode := json.Unmarshal
			if format == "yaml" {
				w = yamlw.NewMetadataWriter(&buf, pr)
				decode = yaml.Unmarshal
			}
			read := func() map[string]any {
				t.Helper()
				var doc map[string]any
				require.NoError(t, decode(buf.Bytes(), &doc))
				buf.Reset()
				return doc
			}
			for _, tables := range [][]*metadata.Table{nil, {}} {
				require.NoError(t, w.SourceMetadata(&metadata.Source{Tables: tables}, true))
				require.Equal(t, []any{}, read()["tables"])
			}
			first := &metadata.Table{Name: "a"}
			second := &metadata.Table{Name: "b", Columns: []*metadata.Column{}}
			src := &metadata.Source{Tables: []*metadata.Table{first, second}}
			for _, table := range src.Tables {
				require.NoError(t, w.TableMetadata(table))
				require.Equal(t, []any{}, read()["columns"])
			}
			require.NoError(t, w.SourceMetadata(src, true))
			got := read()["tables"].([]any)
			require.Len(t, got, 2)
			for _, item := range got {
				require.Equal(t, []any{}, item.(map[string]any)["columns"])
			}
			require.Same(t, first, src.Tables[0])
			require.Nil(t, first.Columns)
			require.NoError(t, w.SourceMetadata(src, false))
			overview := read()
			for _, key := range []string{"tables", "table_count", "view_count"} {
				require.NotContains(t, overview, key)
			}
		})
	}
}
