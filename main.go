// Package main contains sq's main function.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/neilotoole/shelleditor"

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
				// sq has cleaned up, and now exits the way it did before it
				// handled a closed stdout.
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

	// Listen for interrupt (Ctrl-C) or SIGTERM (kill, timeout, docker stop)
	// and call cancelFn. Notify is called here, not in the goroutine, so that
	// the handler is in place before sq does anything that needs cleanup.
	stopCh := make(chan os.Signal, 1)
	signal.Notify(stopCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		for {
			sig := <-stopCh
			// While sq runs the user's editor, the editor has the terminal,
			// and Ctrl-C is the editor's: it gets the interrupt too, and
			// decides what to do, as with git. SIGTERM still stops sq.
			//
			// There's a narrow window: if Ctrl-C makes the editor quit, as
			// it does "code --wait", and the editor has exited before this
			// goroutine reads the signal, Running is false by then, and sq
			// stops too. Editors that don't quit on Ctrl-C, such as vi and
			// nano, aren't affected.
			if sig == os.Interrupt && shelleditor.Running() {
				continue
			}
			break
		}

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
