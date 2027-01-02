package cli

import (
	"embed"
	"reflect"
	"sync"

	"github.com/neilotoole/sq/internal/fielddoc"
	"github.com/neilotoole/sq/libsq"
)

// Keep the writer declarations available in a standalone binary.
//
//go:embed output/jsonw/metadatawriter.go output/jsonw/versionwriter.go output/jsonw/configwriter.go
//go:embed output/jsonw/errorwriter.go
//go:embed output/themewriter.go output/tblwriter.go
//go:embed cmd_help_json.go hostinfo/hostinfo.go buildinfo/buildinfo.go
var outputSources embed.FS

// Parse comments on the first schema request. Use the declaring package
// so embedded fields keep their original documentation.
var outputFieldDocs = sync.OnceValues(func() (func(reflect.Type, string) string, error) {
	metadata, err := libsq.MetadataFieldDocs()
	if err != nil {
		return nil, err
	}
	local, err := fielddoc.Parse(outputSources, reflect.TypeFor[commandRegistry]().PkgPath())
	if err != nil {
		return nil, err
	}
	return func(t reflect.Type, field string) string {
		if text := local(t, field); text != "" {
			return text
		}
		return metadata(t, field)
	}, nil
})
