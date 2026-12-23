package commonw

import (
	"slices"

	"github.com/neilotoole/sq/libsq/source/metadata"
)

// TableWithColumns keeps the columns array present even on a zero-column table.
func TableWithColumns(table *metadata.Table) *metadata.Table {
	if table == nil || table.Columns != nil {
		return table
	}
	result := *table
	result.Columns = []*metadata.Column{}
	return &result
}

// TablesForOutput normalizes required arrays without changing the driver's metadata.
func TablesForOutput(tables []*metadata.Table) []*metadata.Table {
	if tables == nil {
		return []*metadata.Table{}
	}
	var result []*metadata.Table
	for i, table := range tables {
		if normalized := TableWithColumns(table); normalized != table {
			if result == nil {
				result = slices.Clone(tables)
			}
			result[i] = normalized
		}
	}
	if result == nil {
		return tables
	}
	return result
}
