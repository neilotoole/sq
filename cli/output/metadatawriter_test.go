package output_test

import (
	"bytes"
	"testing"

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
