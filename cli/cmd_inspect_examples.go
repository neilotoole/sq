package cli

import (
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// A one-table subset of Sakila keeps the source and table examples consistent.
func sakilaActor() *metadata.Table {
	return &metadata.Table{
		Name:        "actor",
		FQName:      "sakila.public.actor",
		TableType:   sqlz.TableTypeTable,
		DBTableType: "BASE TABLE",
		RowCount:    new(int64(200)),
		Columns: []*metadata.Column{
			{
				Name: "actor_id", Position: 1, PrimaryKey: true, Kind: kind.Int,
				BaseType: "integer", ColumnType: "integer",
				DefaultValue: "nextval('public.actor_actor_id_seq'::regclass)",
			},
			{
				Name: "first_name", Position: 2, Kind: kind.Text,
				BaseType: "character varying", ColumnType: "character varying(45)",
				TypeParams: &sqlz.TypeParams{Length: new(int64(45))},
			},
			{
				Name: "last_name", Position: 3, Kind: kind.Text,
				BaseType: "character varying", ColumnType: "character varying(45)",
				TypeParams: &sqlz.TypeParams{Length: new(int64(45))},
			},
			{
				Name: "last_update", Position: 4, Kind: kind.Datetime,
				BaseType: "timestamp", ColumnType: "timestamp without time zone", DefaultValue: "now()",
			},
		},
	}
}

func sakilaSource() *metadata.Source {
	return &metadata.Source{
		Handle:     "@sakila/pg",
		Location:   location.Parse(drivertype.Pg, "postgres://sakila@localhost/sakila"),
		Name:       "sakila",
		FQName:     "sakila.public",
		Catalog:    "sakila",
		Schema:     "public",
		Driver:     drivertype.Pg,
		DBDriver:   drivertype.Pg,
		User:       "sakila",
		DBProduct:  "PostgreSQL 16.4",
		DBVersion:  "16.4",
		DBSemver:   "v16.4.0",
		TableCount: 1,
		Tables:     []*metadata.Table{sakilaActor()},
	}
}

func exampleSource(w output.MetadataWriter) error {
	return w.SourceMetadata(sakilaSource(), true)
}

func exampleOverview(w output.MetadataWriter) error {
	return w.SourceMetadata(sakilaSource(), false)
}

func exampleSourceProperties() schemagen.PropertyExamples {
	return schemagen.PropertyExamples{
		"driver":        {"postgres", "csv"},
		"db_driver":     {"postgres", "sqlite3"},
		"handle":        {"@sakila/pg"},
		"name_fq":       {"sakila.public"},
		"db_properties": {map[string]any{"max_connections": 100, "server_encoding": "UTF8"}},
	}
}

func exampleTable(w output.MetadataWriter) error {
	return w.TableMetadata(sakilaActor())
}

func exampleTableProperties() schemagen.PropertyExamples {
	return schemagen.PropertyExamples{
		"name_fq":       {"sakila.public.actor"},
		"table_type_db": {"BASE TABLE", "VIEW"},
		"error":         {"no such module: fts5"},
		"definition":    {"CREATE VIRTUAL TABLE docs USING fts5(body)"},
	}
}

func exampleCatalogs(w output.MetadataWriter) error {
	return w.Catalogs("sakila", []string{"postgres", "sakila"})
}

func exampleSchemata(w output.MetadataWriter) error {
	return w.Schemata("public", []*metadata.Schema{
		{Catalog: "sakila", Name: "information_schema", Owner: "postgres"},
		{Catalog: "sakila", Name: "public", Owner: "pg_database_owner"},
	})
}

func exampleDBProperties(w output.MetadataWriter) error {
	return w.DBProperties(map[string]any{
		"autovacuum":      true,
		"max_connections": 100,
		"server_encoding": "UTF8",
	})
}

func exampleColumn() metadata.Column {
	return metadata.Column{
		Name: "rental_rate", Position: 8, Kind: kind.Decimal,
		BaseType: "numeric", ColumnType: "numeric(4,2)", DefaultValue: "4.99",
		TypeParams: &sqlz.TypeParams{Precision: new(int64(4)), Scale: new(int64(2))},
	}
}

func exampleSQLiteColumn() metadata.Column {
	return metadata.Column{
		Name: "actor_id", Position: 1, PrimaryKey: true, AutoIncrement: true,
		BaseType: "INTEGER", ColumnType: "INTEGER", Kind: kind.Int,
	}
}

func exampleForeignKeys() metadata.FKGroup {
	fk := exampleForeignKey()
	return metadata.FKGroup{Outgoing: []*metadata.ForeignKey{&fk}}
}

func exampleCompositeIndex() metadata.Index {
	return metadata.Index{
		Name: "idx_actor_names", Table: "actor", Columns: []string{"last_name", "first_name"}, Type: "BTREE",
	}
}

func exampleColumnProperties() schemagen.PropertyExamples {
	return schemagen.PropertyExamples{
		"position":      {1, 2},
		"base_type":     {"integer", "character varying", "numeric"},
		"column_type":   {"integer", "character varying(45)", "numeric(4,2)"},
		"default_value": {"4.99", "now()", "nextval('public.actor_actor_id_seq'::regclass)"},
	}
}

func exampleForeignKey() metadata.ForeignKey {
	return metadata.ForeignKey{
		Name: "fk_film_language", Table: "film", Columns: []string{"language_id"},
		RefTable: "language", RefColumns: []string{"language_id"},
	}
}
