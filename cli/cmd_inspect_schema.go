package cli

import (
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func inspectTableModel() schemagen.Model {
	typeParams := schemagen.ModelOf[sqlz.TypeParams]("TypeParams", "Parameters and modifiers of a database type.",
		schemagen.ModelOf[sqlz.TimeZone]("TimeZone", "A declared time zone clause or name.").
			WithConstraints(schemagen.OneOfRequired("clause", "name"),
				schemagen.StringEnum("clause", sqlz.WithTimeZone, sqlz.WithLocalTimeZone))).
		WithConstraints(schemagen.MinProperties(1))
	column := schemagen.ModelOf[metadata.Column]("Column", "A column of a table or view.",
		typeParams,
		schemagen.ModelOf[sqlz.TypeInfo]("TypeInfo", "The built-in type underlying a user-defined type.")).
		WithConstraints(schemagen.Minimum("position", 1), schemagen.StringEnum("kind", kind.All()...)).
		WithExamples(exampleColumn(), exampleSQLiteColumn()).
		WithPropertyExamples(exampleColumnProperties())
	foreignKey := schemagen.ModelOf[metadata.ForeignKey]("ForeignKey",
		"A foreign key constraint that may reference the same table or another table.").
		WithConstraints(schemagen.MinItems("columns", 1), schemagen.MinItems("ref_columns", 1)).
		WithExamples(exampleForeignKey())
	return schemagen.ModelOf[metadata.Table]("Table", "A table or view in a data source.",
		column,
		schemagen.ModelOf[metadata.Layout]("Layout", "A table's sort order and partitioning.",
			schemagen.ModelOf[metadata.SortKeyPart]("SortKeyPart", "A sort column or expression and its direction.").
				WithConstraints(schemagen.OneOfRequired("column", "expr"),
					schemagen.StringEnum("direction", metadata.SortAsc, metadata.SortDesc),
					schemagen.StringEnum("nulls", metadata.NullsFirst, metadata.NullsLast)),
			schemagen.ModelOf[metadata.Partitioning]("Partitioning", "A partitioning method and its keys.",
				schemagen.ModelOf[metadata.KeyPart]("KeyPart", "A partition column or expression.").
					WithConstraints(schemagen.OneOfRequired("column", "expr"))).
				WithConstraints(schemagen.StringEnum("method", metadata.PartitionRange, metadata.PartitionList,
					metadata.PartitionHash, metadata.PartitionKey, metadata.PartitionValue))).
			WithConstraints(schemagen.MinProperties(1), schemagen.MinItems("sort_order", 1)),
		schemagen.ModelOf[metadata.CheckConstraint]("CheckConstraint", "A CHECK constraint on a table."),
		schemagen.ModelOf[metadata.Index]("Index", "An index on a table.").
			WithConstraints(schemagen.MinItems("columns", 1)).WithExamples(exampleCompositeIndex()),
		schemagen.ModelOf[metadata.Trigger]("Trigger", "A trigger associated with a table or view."),
		schemagen.ModelOf[metadata.UniqueConstraint]("UniqueConstraint",
			"A UNIQUE constraint on a table. Primary keys are reported separately.").
			WithConstraints(schemagen.MinItems("columns", 1)),
		schemagen.ModelOf[metadata.FKGroup]("ForeignKeyGroup",
			"The outgoing and incoming foreign keys of a table.", foreignKey).
			WithConstraints(schemagen.MinProperties(1)).WithExamples(exampleForeignKeys())).
		WithConstraints(
			// The minimum must come first, because OrNull replaces the integer type.
			schemagen.Minimum("row_count", 0),
			schemagen.OrNull("row_count"),
			schemagen.Minimum("size", 0),
			schemagen.StringEnum("table_type", sqlz.TableTypeTable, sqlz.TableTypeView,
				sqlz.TableTypeMaterializedView, sqlz.TableTypeVirtual),
		).
		WithPropertyExamples(exampleTableProperties())
}

func inspectContracts() []schemagen.Contract {
	table := inspectTableModel()
	dialect := schemagen.ModelOf[metadata.Dialect]("Dialect", "The SQL dialect executed by the source.")
	sourceProperties := exampleSourceProperties()
	catalogs := schemagen.RootOf[[]jsonw.CatalogEntry](
		schemagen.ModelOf[jsonw.CatalogEntry]("Catalog", "A database catalog available on the source."),
	).WithExamples(metadataExample(exampleCatalogs), []jsonw.CatalogEntry{})
	schemata := schemagen.RootOf[[]jsonw.SchemaEntry](
		schemagen.ModelOf[jsonw.SchemaEntry]("Schema", "A database schema in the active catalog."),
	).WithExamples(metadataExample(exampleSchemata), []jsonw.SchemaEntry{})
	return []schemagen.Contract{
		{
			Mode:        flag.InspectCatalogs,
			Title:       "sq inspect @src --catalogs --json",
			Description: "Catalogs available to a source.",
			Root:        catalogs,
		},
		{
			Mode:  flag.InspectDBProps,
			Title: "sq inspect @src --dbprops --json",
			Description: "Driver-specific database properties, keyed by name. The keys and value types vary by driver " +
				"and database version. Values may be scalars, objects, arrays or null. Some drivers mask " +
				"recognized credentials.",
			Root: schemagen.RootOf[map[string]any]().
				WithExamples(metadataExample(exampleDBProperties), map[string]any{}),
		},
		{
			Mode:        flag.InspectOverview,
			Title:       "sq inspect @src --overview --json",
			Description: "Source metadata without the table listing, table count or view count.",
			Omit:        []string{"tables", "table_count", "view_count"},
			Root: schemagen.RootOf[metadata.Source](dialect).
				WithConstraints(schemagen.Minimum("size", 0)).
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
			Root: schemagen.RootOf[metadata.Source](table, dialect).
				WithConstraints(schemagen.Minimum("size", 0), schemagen.Minimum("table_count", 0),
					schemagen.Minimum("view_count", 0)).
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
