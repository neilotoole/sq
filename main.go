// Package main contains sq's main function.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/libsq/core/errz"
)

func main() {
	const shutdownTimeout = time.Second * 2

	var err error
	ctx, cancelFn := context.WithCancel(context.Background())
	defer func() {
		cancelFn()
		if err != nil {
			if cli.IsStdoutBrokenPipe(err) {
				// sq has cleaned up, and now exits as it would have if it
				// hadn't handled SIGPIPE.
				exitBrokenPipe()
			}

			if code := errz.ExitCode(err); code > 0 {
				os.Exit(code)
			}

			os.Exit(1)
		}
	}()

	// When the reader of stdout goes away, as in "sq ... | head", the next
	// write to stdout raises SIGPIPE. By default, the Go runtime then kills
	// the process, so sq's cleanup never runs and its temp files stay behind.
	// Asking for SIGPIPE makes the write fail with EPIPE instead, and that
	// error ends the command normally. Nothing reads pipeCh: SIGPIPE also
	// arrives for a broken pipe or socket elsewhere, which the code that did
	// the write handles, so it must not cancel the run.
	pipeCh := make(chan os.Signal, 1)
	signal.Notify(pipeCh, syscall.SIGPIPE)

	go func() {
		// Listen for interrupt (Ctrl-C) or SIGTERM (kill, timeout, docker
		// stop) and call cancelFn.
		stopCh := make(chan os.Signal, 1)
		signal.Notify(stopCh, os.Interrupt, syscall.SIGTERM)

		<-stopCh

		// The context cancellation should propagate down the stack,
		// and cli.Execute should return, with the context.Canceled error.
		cancelFn()

		// But... in theory the main goroutine could be blocked on something.
		// So, we have some hard shutdown possibilities.
		select {
		case <-time.After(shutdownTimeout):
			// We've waited long enough for a graceful shutdown.
			cli.PrintError(ctx, nil, errz.New("hard shutdown (timeout)"))
		case <-stopCh:
			// We received a second interrupt from the user: they're really
			// serious about exiting.
			cli.PrintError(ctx, nil, errz.New("hard shutdown"))
		}
		os.Exit(1)
	}()

	err = cli.Execute(ctx, os.Stdin, os.Stdout, os.Stderr, os.Args[1:])
}

// exitBrokenPipe ends the process the way the Go runtime does when a program
// doesn't handle SIGPIPE: killed by SIGPIPE, which the shell reports as exit
// status 141. That's also what jq and most other tools do. The runtime offers
// no direct way to do this: a SIGPIPE sent with kill is ignored. But once
// SIGPIPE is no longer handled, a write to the broken stdout makes the runtime
// kill the process. The os.Exit is a fallback, in case that write succeeds.
func exitBrokenPipe() {
	signal.Reset(syscall.SIGPIPE)
	_, _ = os.Stdout.Write([]byte{'\n'})
	os.Exit(128 + int(syscall.SIGPIPE)) //nolint:revive // Only called from main's exit path.
}
