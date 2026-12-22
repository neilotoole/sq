package cli

import (
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/internal/outputschema"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func inspectTableModel() outputschema.Model {
	typeParams := outputschema.ModelOf[sqlz.TypeParams]("TypeParams", "Parameters and modifiers of a database type.",
		outputschema.ModelOf[sqlz.TimeZone]("TimeZone", "A declared time zone clause or name.").
			WithConstraints(outputschema.OneOfRequired("clause", "name"),
				outputschema.StringEnum("clause", sqlz.WithTimeZone, sqlz.WithLocalTimeZone))).
		WithConstraints(outputschema.MinProperties(1))
	column := outputschema.ModelOf[metadata.Column]("Column", "A column of a table or view.",
		typeParams,
		outputschema.ModelOf[sqlz.TypeInfo]("TypeInfo", "The built-in type underlying a user-defined type.")).
		WithConstraints(outputschema.Minimum("position", 1), outputschema.StringEnum("kind", kind.All()...)).
		WithExamples(exampleColumn(), exampleSQLiteColumn()).
		WithPropertyExamples(exampleColumnProperties())
	foreignKey := outputschema.ModelOf[metadata.ForeignKey]("ForeignKey",
		"A foreign key constraint that may reference the same table or another table.").
		WithConstraints(outputschema.MinItems("columns", 1), outputschema.MinItems("ref_columns", 1)).
		WithExamples(exampleForeignKey())
	return outputschema.ModelOf[metadata.Table]("Table", "A table or view in a data source.",
		column,
		outputschema.ModelOf[metadata.Layout]("Layout", "A table's sort order and partitioning.",
			outputschema.ModelOf[metadata.SortKeyPart]("SortKeyPart", "A sort column or expression and its direction.").
				WithConstraints(outputschema.OneOfRequired("column", "expr"),
					outputschema.StringEnum("direction", metadata.SortAsc, metadata.SortDesc),
					outputschema.StringEnum("nulls", metadata.NullsFirst, metadata.NullsLast)),
			outputschema.ModelOf[metadata.Partitioning]("Partitioning", "A partitioning method and its keys.",
				outputschema.ModelOf[metadata.KeyPart]("KeyPart", "A partition column or expression.").
					WithConstraints(outputschema.OneOfRequired("column", "expr"))).
				WithConstraints(outputschema.StringEnum("method", metadata.PartitionRange, metadata.PartitionList,
					metadata.PartitionHash, metadata.PartitionKey, metadata.PartitionValue))).
			WithConstraints(outputschema.MinProperties(1), outputschema.MinItems("sort_order", 1)),
		outputschema.ModelOf[metadata.CheckConstraint]("CheckConstraint", "A CHECK constraint on a table."),
		outputschema.ModelOf[metadata.Index]("Index", "An index on a table.").
			WithConstraints(outputschema.MinItems("columns", 1)).WithExamples(exampleCompositeIndex()),
		outputschema.ModelOf[metadata.Trigger]("Trigger", "A trigger associated with a table or view."),
		outputschema.ModelOf[metadata.UniqueConstraint]("UniqueConstraint",
			"A UNIQUE constraint on a table. Primary keys are reported separately.").
			WithConstraints(outputschema.MinItems("columns", 1)),
		outputschema.ModelOf[metadata.FKGroup]("ForeignKeyGroup",
			"The outgoing and incoming foreign keys of a table.", foreignKey).
			WithConstraints(outputschema.MinProperties(1)).WithExamples(exampleForeignKeys())).
		WithConstraints(
			outputschema.Minimum("row_count", -1),
			outputschema.Minimum("size", 0),
			outputschema.StringEnum("table_type", sqlz.TableTypeTable, sqlz.TableTypeView,
				sqlz.TableTypeMaterializedView, sqlz.TableTypeVirtual),
		).
		WithPropertyExamples(exampleTableProperties())
}

func inspectContracts() []outputschema.Contract {
	table := inspectTableModel()
	sourceProperties := exampleSourceProperties()
	catalogs := outputschema.RootOf[[]jsonw.CatalogEntry](
		outputschema.ModelOf[jsonw.CatalogEntry]("Catalog", "A database catalog available on the source."),
	).WithExamples(metadataExample(exampleCatalogs), []jsonw.CatalogEntry{})
	schemata := outputschema.RootOf[[]jsonw.SchemaEntry](
		outputschema.ModelOf[jsonw.SchemaEntry]("Schema", "A database schema in the active catalog."),
	).WithExamples(metadataExample(exampleSchemata), []jsonw.SchemaEntry{})
	return []outputschema.Contract{
		{
			Mode:        flag.InspectCatalogs,
			Title:       "sq inspect @src --catalogs --json",
			Description: "Catalogs available to a source.",
			Root:        catalogs,
		},
		{
			Mode:        flag.InspectDBProps,
			Title:       "sq inspect @src --dbprops --json",
			Description: "Driver-specific database properties.",
			Root: outputschema.RootOf[map[string]any]().
				WithExamples(metadataExample(exampleDBProperties), map[string]any{}),
		},
		{
			Mode:        flag.InspectOverview,
			Title:       "sq inspect @src --overview --json",
			Description: "Source metadata without the table listing, table count or view count.",
			Omit:        []string{"tables", "table_count", "view_count"},
			Root: outputschema.RootOf[metadata.Source]().
				WithConstraints(outputschema.Minimum("size", 0)).
				WithPropertyExamples(sourceProperties).
				WithExamples(metadataExample(exampleOverview)),
		},
		{
			Mode:        flag.InspectSchemata,
			Title:       "sq inspect @src --schemata --json",
			Description: "Schemas in the active catalog.",
			Root:        schemata,
		},
		{
			Mode:        inspectSource,
			Title:       "sq inspect @src --json",
			Description: "Source metadata including tables and views.",
			Root: outputschema.RootOf[metadata.Source](table).
				WithConstraints(outputschema.Minimum("size", 0), outputschema.Minimum("table_count", 0),
					outputschema.Minimum("view_count", 0)).
				WithPropertyExamples(sourceProperties).
				WithExamples(metadataExample(exampleSource)),
		},
		{
			Mode:        inspectTable,
			Title:       "sq inspect @src.table --json",
			Description: "Table or view metadata.",
			Root:        table.WithExamples(metadataExample(exampleTable)),
		},
	}
}
