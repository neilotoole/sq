package cli

import (
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/internal/outputschema"
)

func schemaInfoModel() outputschema.Model {
	return outputschema.ModelOf[buildinfo.JSONSchema]("JSONSchema", "The schema revision, catalog and global schema URLs.")
}

func versionContracts() []outputschema.Contract {
	root := outputschema.RootOf[jsonw.VersionInfo](
		schemaInfoModel(),
		outputschema.ModelOf[hostinfo.Info]("Host", "Operating system and architecture."),
	).WithExamples(exampleVersion())
	return []outputschema.Contract{{
		Title: "sq version --json", Description: "Build, JSON Schema and host details.", Root: root,
	}}
}
