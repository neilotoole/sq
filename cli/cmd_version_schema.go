package cli

import (
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/internal/outputschema"
)

func versionContracts() []outputschema.Contract {
	root := outputschema.RootOf[jsonw.VersionInfo](
		outputschema.ModelOf[buildinfo.JSONSchema]("JSONSchema", "The output schema revision and its catalog."),
		outputschema.ModelOf[hostinfo.Info]("Host", "Operating system and architecture."),
	).WithExamples(exampleVersion())
	return []outputschema.Contract{{
		Title: "sq version --json", Description: "Build, JSON Schema and host details.", Root: root,
	}}
}
