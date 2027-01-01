package sqlserver

import (
	"log/slog"
	"time"

	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/driver"
)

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

// NewDriver returns a driver that waits for up to cancelLimit for the outcome of a write that was
// canceled.
func NewDriver(log *slog.Logger, grace *shutdown.Grace, cancelLimit time.Duration) driver.SQLDriver {
	return &driveri{log: log, shutdown: grace, cancelLimit: cancelLimit}
}
