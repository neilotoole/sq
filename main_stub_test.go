package main

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/libsq/core/shutdown"
)

// envarStubHold, when set in a child process, makes sq run executeStub instead of a
// command. Its value is how long the stub takes to finish once it's interrupted.
const envarStubHold = "SQ_TEST_STUB_HOLD"

// msgStubHold is the message of the hold of executeStub.
const msgStubHold = "Waiting for the stub"

// executeStub stands in for cli.Execute with a command whose driver, once it's
// interrupted, takes the time in envarStubHold to finish. The time after a "-" is
// without a hold.
func executeStub(ctx context.Context, grace *shutdown.Grace, _ *os.File, stdout, stderr io.Writer, _ []string) error {
	val, noHold := strings.CutPrefix(os.Getenv(envarStubHold), "-")
	d, err := time.ParseDuration(val)
	if err != nil {
		return err
	}
	grace.SetNotify(func(msg string) { _, _ = io.WriteString(stderr, msg+"\n") })
	if !noHold {
		release := grace.Hold(msgStubHold)
		defer release()
	}
	_, _ = io.WriteString(stdout, "ready\n")
	<-ctx.Done()
	time.Sleep(d)
	cli.PrintError(ctx, nil, ctx.Err())
	return ctx.Err()
}
