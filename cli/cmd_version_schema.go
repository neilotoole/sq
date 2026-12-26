package cli

import (
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/schemagen"
)

func schemaInfoModel() schemagen.Model {
	return schemagen.ModelOf[buildinfo.JSONSchema]("JSONSchema", "The schema revision, catalog and global schema URLs.")
}

func versionContracts() []schemagen.Contract {
	root := schemagen.RootOf[jsonw.VersionInfo](
		schemaInfoModel(),
		schemagen.ModelOf[hostinfo.Info]("Host", "Operating system and architecture."),
	).WithConstraints(schemagen.OrNull("latest_version")).WithExamples(exampleVersion())
	return []schemagen.Contract{{
		Title: "sq version --json", Description: "Build, JSON Schema and host details.", Root: root,
	}}
}
