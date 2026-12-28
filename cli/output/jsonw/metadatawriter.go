package jsonw

import (
	"io"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// mdWriter implements output.MetadataWriter for JSON.
type mdWriter struct {
	out io.Writer
	pr  *output.Printing
}

// NewMetadataWriter returns a new output.MetadataWriter instance
// that outputs metadata in JSON.
func NewMetadataWriter(out io.Writer, pr *output.Printing) output.MetadataWriter {
	pr = pr.Scoped(theme.ScopeJSON)
	return &mdWriter{out: out, pr: pr}
}

// DriverMetadata implements output.MetadataWriter.
func (w *mdWriter) DriverMetadata(md []driver.Metadata) error {
	return writeJSON(w.out, w.pr, md)
}

// TableMetadata implements output.MetadataWriter.
func (w *mdWriter) TableMetadata(md *metadata.Table) error {
	return writeJSON(w.out, w.pr, commonw.TableWithColumns(md))
}

// SourceMetadata implements output.MetadataWriter.
func (w *mdWriter) SourceMetadata(md *metadata.Source, showSchema bool) error {
	md2 := *md // Shallow copy is fine
	if w.pr.Redact {
		md2.Location = location.RedactForDriver(md2.Location, md2.Driver, md2.SecretsResolved)
	}

	if showSchema {
		md2.Tables = commonw.TablesForOutput(md2.Tables)
		return writeJSON(w.out, w.pr, &md2)
	}

	// Don't render "tables", "table_count", and "view_count"
	type mdNoSchema struct { //nolint:govet // field alignment
		metadata.Source
		Tables     *[]*metadata.Table `json:"tables,omitempty"`
		TableCount *int64             `json:"table_count,omitempty"`
		ViewCount  *int64             `json:"view_count,omitempty"`
	}

	return writeJSON(w.out, w.pr, &mdNoSchema{Source: md2})
}

// DBProperties implements output.MetadataWriter.
func (w *mdWriter) DBProperties(props map[string]any) error {
	if props == nil {
		props = map[string]any{}
	}
	return writeJSON(w.out, w.pr, props)
}

// CatalogEntry is one element of the JSON catalog listing.
type CatalogEntry struct {
	// Name is the database catalog name.
	Name string `json:"catalog"`
	// Active is true for the current catalog and omitted for all others.
	Active bool `json:"active,omitempty"`
}

// Catalogs implements output.MetadataWriter.
func (w *mdWriter) Catalogs(currentCatalog string, catalogs []string) error {
	cats := make([]CatalogEntry, len(catalogs))
	for i, c := range catalogs {
		cats[i] = CatalogEntry{Name: c, Active: c == currentCatalog}
	}
	return writeJSON(w.out, w.pr, cats)
}

// SchemaEntry is one element of the JSON schema listing.
type SchemaEntry struct {
	metadata.Schema
	// Active is true for the current schema and omitted for all others.
	Active bool `json:"active,omitempty"`
}

// Schemata implements output.MetadataWriter.
func (w *mdWriter) Schemata(currentSchema string, schemas []*metadata.Schema) error {
	entries := make([]SchemaEntry, len(schemas))
	for i, s := range schemas {
		entries[i] = SchemaEntry{Schema: *s, Active: s.Name == currentSchema}
	}
	return writeJSON(w.out, w.pr, entries)
}
