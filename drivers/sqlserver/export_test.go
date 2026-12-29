package sqlserver

// FormatColumnType exports formatColumnType, the driver's rule for
// rebuilding column_type from base_type, type_schema and type_params, for
// the column-type tests.
var FormatColumnType = formatColumnType

// SizeBytesExpr exports sizeBytesExpr, the driver's calculation of a
// database's size.
const SizeBytesExpr = sizeBytesExpr

// GetPrimaryKeyColumns and GetMSSQLIndexes export the metadata queries that
// must not wait for DDL on other tables (gh1018).
var (
	GetPrimaryKeyColumns = getPrimaryKeyColumns
	GetMSSQLIndexes      = getMSSQLIndexes
)

// GetTableMetadata and GetSourceMetadata export the metadata loaders, so that a
// test can call them on connections that impersonate another user.
var (
	GetTableMetadata  = getTableMetadata
	GetSourceMetadata = getSourceMetadata
)
