package cli

import (
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/internal/outputschema"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// These projections mirror the writer-local wrappers in jsonw/metadatawriter.go.
type catalogListing struct {
	Catalog string `json:"catalog" jsonschema_description:"Catalog name."`
	Active  bool   `json:"active,omitempty" jsonschema_description:"True for the current catalog."`
}

type schemaListing struct {
	metadata.Schema
	Active bool `json:"active,omitempty" jsonschema_description:"True for the current schema."`
}

func inspectContracts() []outputschema.Contract {
	column := outputschema.ModelOf[metadata.Column]("Column", "A column of a table or view.").
		WithExamples(exampleColumn()).
		WithPropertyExamples(exampleColumnProperties())
	foreignKey := outputschema.ModelOf[metadata.ForeignKey]("ForeignKey",
		"A foreign key constraint that may reference the same table or another table.").
		WithExamples(exampleForeignKey())
	table := outputschema.ModelOf[metadata.Table]("Table", "A table or view in a data source.",
		column,
		outputschema.ModelOf[metadata.CheckConstraint]("CheckConstraint", "A CHECK constraint on a table."),
		outputschema.ModelOf[metadata.Index]("Index", "An index on a table."),
		outputschema.ModelOf[metadata.Trigger]("Trigger", "A trigger associated with a table."),
		outputschema.ModelOf[metadata.UniqueConstraint]("UniqueConstraint",
			"A UNIQUE constraint on a table. Primary keys are reported separately."),
		outputschema.ModelOf[metadata.FKGroup]("ForeignKeyGroup",
			"The outgoing and incoming foreign keys of a table.", foreignKey)).
		WithPropertyExamples(exampleTableProperties())
	sourceProperties := exampleSourceProperties()
	catalogs := outputschema.RootOf[[]catalogListing](
		outputschema.ModelOf[catalogListing]("Catalog", "A database catalog available on the source."),
	).WithMetadataExample(exampleCatalogs)
	schemata := outputschema.RootOf[[]schemaListing](
		outputschema.ModelOf[schemaListing]("Schema", "A database schema in the active catalog."),
	).WithMetadataExample(exampleSchemata)
	return []outputschema.Contract{
		{
			Command:     "inspect",
			Mode:        flag.InspectCatalogs,
			Title:       "sq inspect @src --catalogs --json",
			Description: "Catalogs available to a source.",
			Root:        catalogs,
		},
		{
			Command:     "inspect",
			Mode:        flag.InspectDBProps,
			Title:       "sq inspect @src --dbprops --json",
			Description: "Driver-specific database properties.",
			Root:        outputschema.RootOf[map[string]any]().WithMetadataExample(exampleDBProperties),
		},
		{
			Command:     "inspect",
			Mode:        flag.InspectOverview,
			Title:       "sq inspect @src --overview --json",
			Description: "Source metadata without tables.",
			Root: outputschema.RootOf[metadata.Source]().
				WithPropertyExamples(sourceProperties).
				WithMetadataExample(exampleOverview),
		},
		{
			Command:     "inspect",
			Mode:        flag.InspectSchemata,
			Title:       "sq inspect @src --schemata --json",
			Description: "Schemas in the active catalog.",
			Root:        schemata,
		},
		{
			Command:     "inspect",
			Mode:        inspectSource,
			Title:       "sq inspect @src --json",
			Description: "Source metadata including tables and views.",
			Root: outputschema.RootOf[metadata.Source](table).
				WithPropertyExamples(sourceProperties).
				WithMetadataExample(exampleSource),
		},
		{
			Command:     "inspect",
			Mode:        inspectTable,
			Title:       "sq inspect @src.table --json",
			Description: "Table or view metadata.",
			Root:        table.WithMetadataExample(exampleTable),
		},
	}
}
