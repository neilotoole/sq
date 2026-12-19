// Package outputschema describes the JSON output of sq commands. Both the CLI
// and the release tooling use the same models and JSON Schema renderer.
package outputschema

import (
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Contract is one entry in the JSON Schema catalog.
type Contract struct {
	Command     string
	Mode        string
	Title       string
	Description string
	root        model
}

// Path returns the schema's path relative to its collection.
func (c Contract) Path() string {
	path := strings.ReplaceAll(c.Command, " ", "/")
	if c.Mode != "" {
		path += "--" + c.Mode
	}
	return "cmd/" + path + ".schema.json"
}

// All returns the contracts in catalog order.
func All() []Contract {
	drv := modelOf[driver.Metadata]("Driver", "A database or document driver available to sq.").
		withExamples(exampleCSVDriver()).
		withPropertyExamples(exampleDriverProperties())
	driverList := rootOf[[]driver.Metadata](drv).withMetadataExample(exampleDriverList)
	return append([]Contract{
		{"driver ls", "", "sq driver ls --json", "Drivers available to sq.", driverList},
	}, inspectContracts()...)
}

// Lookup selects the contract for a command path (without "sq") and mode.
// Single-output commands use an empty mode.
func Lookup(command, mode string) (Contract, error) {
	for _, c := range All() {
		if c.Command == command && c.Mode == mode {
			return c, nil
		}
	}
	return Contract{}, errz.Errorf("no JSON Schema for sq %s (mode %q)", command, mode)
}

func inspectContracts() []Contract {
	column := modelOf[metadata.Column]("Column", "A column of a table or view.").
		withExamples(exampleColumn()).
		withPropertyExamples(exampleColumnProperties())
	foreignKey := modelOf[metadata.ForeignKey]("ForeignKey",
		"A foreign key constraint that may reference the same table or another table.").
		withExamples(exampleForeignKey())
	table := modelOf[metadata.Table]("Table", "A table or view in a data source.",
		column,
		modelOf[metadata.CheckConstraint]("CheckConstraint", "A CHECK constraint on a table."),
		modelOf[metadata.Index]("Index", "An index on a table."),
		modelOf[metadata.Trigger]("Trigger", "A trigger associated with a table."),
		modelOf[metadata.UniqueConstraint]("UniqueConstraint",
			"A UNIQUE constraint on a table. Primary keys are reported separately."),
		modelOf[metadata.FKGroup]("ForeignKeyGroup", "The outgoing and incoming foreign keys of a table.", foreignKey)).
		withPropertyExamples(exampleTableProperties())
	sourceProperties := exampleSourceProperties()
	catalogs := rootOf[[]catalogListing](
		modelOf[catalogListing]("Catalog", "A database catalog available on the source."),
	).withMetadataExample(exampleCatalogs)
	schemata := rootOf[[]schemaListing](
		modelOf[schemaListing]("Schema", "A database schema in the active catalog."),
	).withMetadataExample(exampleSchemata)
	return []Contract{
		{"inspect", "catalogs", "sq inspect @src --catalogs --json", "Catalogs available to a source.", catalogs},
		{
			"inspect", "dbprops", "sq inspect @src --dbprops --json", "Driver-specific database properties.",
			rootOf[map[string]any]().withMetadataExample(exampleDBProperties),
		},
		{
			"inspect", "overview", "sq inspect @src --overview --json", "Source metadata without tables.",
			rootOf[metadata.Source]().withPropertyExamples(sourceProperties).withMetadataExample(exampleOverview),
		},
		{"inspect", "schemata", "sq inspect @src --schemata --json", "Schemas in the active catalog.", schemata},
		{
			"inspect", "source", "sq inspect @src --json", "Source metadata including tables and views.",
			rootOf[metadata.Source](table).withPropertyExamples(sourceProperties).withMetadataExample(exampleSource),
		},
		{
			"inspect", "table", "sq inspect @src.table --json", "Table or view metadata.",
			table.withMetadataExample(exampleTable),
		},
	}
}
