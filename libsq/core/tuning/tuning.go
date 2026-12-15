// Package tuning contains tuning options.
package tuning

import (
	"time"

	"github.com/neilotoole/sq/libsq/core/datasize"
	"github.com/neilotoole/sq/libsq/core/options"
)

var OptMaxRetryInterval = options.NewDuration(
	"retry.max-interval",
	nil,
	time.Second*3,
	"Max interval between retries",
	`The maximum interval to wait between retries. If an operation is
retryable (for example, if the DB has too many clients), repeated retry
operations back off, typically using a Fibonacci backoff.`,
	options.TagSource,
)

var OptErrgroupLimit = options.NewInt(
	"tuning.errgroup-limit",
	nil,
	16,
	nil,
	"Max goroutines in any one errgroup",
	`Controls the maximum number of goroutines that can be spawned by an errgroup.
Note that this is the limit for any one errgroup, but not a ceiling on the total
number of goroutines spawned, as some errgroups may themselves start an
errgroup.

This option also limits how many tables "sq diff" compares at once. With --data,
each table compared runs a query on each side of the diff, so the default of 16
means up to 16 concurrent data queries per side: 32 on one source, when both
sides are tables of the same source. Raise it to diff many tables faster, if the
databases can serve that many queries at once, or lower it to reduce the load
on them.

A SQL database source whose conn.max-open is above 0 can lower this limit for a
data diff ("sq diff --data" or "--all"). Each table data query holds a connection
until it's done, so the diff compares at most conn.max-open tables at once, or
half that when both sides are tables of the same source. A comparison fails if
it needs two connections to a source whose conn.max-open is 1. A table can still
be compared with a missing table from the same source.`,
	options.TagTuning,
)

var OptRecBufSize = options.NewInt(
	"tuning.record-buffer",
	nil,
	1024,
	nil,
	"Size of record buffer",
	`Controls the size of the channel for buffering records.`,
	options.TagTuning,
)

var OptFlushThreshold = datasize.NewOpt(
	"tuning.output-flush-threshold",
	nil,
	datasize.MustParseString("1000B"),
	"Output writer buffer flush threshold.",
	`Size after which output writers should flush any internal buffer.
Generally, it is not necessary to fiddle this knob.

Use units B, KB, MB, GB, etc. For example, 64KB, or 10MB. If no unit specified,
bytes are assumed.`,
	options.TagTuning,
)

var OptBufSpillLimit = datasize.NewOpt(
	"tuning.buffer-spill-limit",
	nil,
	datasize.MustParseString("1MB"),
	"Buffer swap file memory limit",
	`Size after which in-memory temp buffers spill to disk.

Use units B, KB, MB, GB, etc. For example, 64KB, or 10MB. If no unit specified,
bytes are assumed.`,
	options.TagTuning,
)
