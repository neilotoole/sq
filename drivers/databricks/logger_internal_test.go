package databricks

import (
	"testing"

	dbxlogger "github.com/databricks/databricks-sql-go/logger"
	"github.com/stretchr/testify/require"
)

// TestDriverLoggerDisabled checks that the package's init turns off
// databricks-sql-go's zerolog logger, which otherwise writes JSON to the
// process's stderr. A testrun can't observe that stderr, so this checks the
// logger's level instead.
func TestDriverLoggerDisabled(t *testing.T) {
	require.Equal(t, "disabled", dbxlogger.Logger.GetLevel().String())
}
