package cassandra

import "github.com/neilotoole/sq/libsq/core/options"

// OptAllowFullScan allows an SLQ query to read a whole table to return some of
// its rows, or a result computed from them.
var OptAllowFullScan = options.NewBool(
	"driver.cassandra.allow-full-scan",
	nil,
	false,
	"Allow queries that read a whole Cassandra table",
	`Allow a query that has to read a whole Cassandra table but doesn't return every
row, such as a join, or a filter that has neither the whole partition key nor an
indexed column. Such a query can be slow, and can load every node of the cluster,
so by default sq refuses it. Reading a whole table to return all of its rows, or
only to count them, is always allowed. This option doesn't affect "sq sql".`,
	options.TagSource,
	"cassandra",
)
