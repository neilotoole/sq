package bigquery

import (
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
)

// OptMaxBytesBilled limits the bytes that BigQuery can bill for each query or
// statement. If zero, sq sends no limit.
var OptMaxBytesBilled = options.NewInt(
	"driver.bigquery.max-bytes-billed",
	nil,
	10737418240, // 10 GiB
	func(n int) error {
		if n < 0 {
			return errz.Errorf("invalid value for {driver.bigquery.max-bytes-billed}: %d: must not be negative", n)
		}
		return nil
	},
	"Max bytes that BigQuery can bill for a query",
	`Maximum number of bytes that BigQuery can bill for each query or statement. The
default is 10 GiB (10737418240). BigQuery refuses a query that would bill more,
before running it. If zero, sq sends no limit, and the BigQuery project's own
default applies, if it has one.`,
	options.TagSource,
	options.TagSQL,
	"bigquery",
)
