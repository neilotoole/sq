// Package tuning contains tuning options.
package tuning

import (
	"time"

	"github.com/neilotoole/sq/libsq/core/datasize"
	"github.com/neilotoole/sq/libsq/core/options"
)

// OptMaxRetryInterval is the total time to spend retrying an operation. In spite
// of its name, it isn't the interval between attempts, which package retry sets.
var OptMaxRetryInterval = options.NewDuration(
	"retry.max-interval",
	nil,
	time.Second*3,
	"Max total time to spend retrying",
	`The maximum total time to spend retrying an operation. If an operation is
retryable (for example, if the DB has too many clients), sq tries it again,
waiting longer between attempts, until it succeeds or this time runs out.`,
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

A data diff ("sq diff --data" or "--all") uses the lower positive connection
pool limit for concurrent table pairs, or half the limit when both sides share
a pool. An unlimited embedded pool lets the peer pool govern its own reads.
Remote sources can also have connection limits on a server or proxy. A
comparison fails if it needs two connections from a pool whose limit is 1.
A table can still be compared with a missing table from the same source.`,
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
