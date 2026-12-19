package cli

import (
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/internal/outputschema"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func exampleDriverList(w output.MetadataWriter) error {
	return w.DriverMetadata([]driver.Metadata{
		{
			Type:        drivertype.Pg,
			Description: "PostgreSQL",
			Doc:         "https://github.com/jackc/pgx",
			IsSQL:       true,
			DefaultPort: 5432,
		},
		{
			Type:          drivertype.SQLite,
			Description:   "SQLite",
			Doc:           "https://github.com/mattn/go-sqlite3",
			IsSQL:         true,
			IsEmbeddedSQL: true,
		},
	})
}

func exampleCSVDriver() driver.Metadata {
	return driver.Metadata{
		Type:        drivertype.CSV,
		Description: "Comma-Separated Values",
		Doc:         "https://en.wikipedia.org/wiki/Comma-separated_values",
		Monotable:   true,
	}
}

func exampleDriverProperties() outputschema.PropertyExamples {
	return outputschema.PropertyExamples{
		"type":         {"postgres", "sqlite3", "csv"},
		"default_port": {5432, 0},
	}
}
