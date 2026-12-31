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
	"github.com/neilotoole/sq/libsq/core/shutdown"
)

func main() {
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
	//
	// shelleditor.Notify is signal.Notify, except that a Ctrl-C while sq
	// runs the user's editor is the editor's, as with git: the editor gets
	// it too, and decides what to do. That holds even when the Ctrl-C quits
	// the editor, as it does "code --wait". SIGTERM always stops sq.
	stopCh := make(chan os.Signal, 1)
	shelleditor.Notify(stopCh, os.Interrupt, syscall.SIGTERM)
	// SIGHUP arrives when the terminal closes. Under nohup it's ignored, and
	// Notify would undo that.
	if !signal.Ignored(syscall.SIGHUP) {
		shelleditor.Notify(stopCh, syscall.SIGHUP)
	}

	grace := shutdown.New()
	go func() {
		<-stopCh

		// The context cancellation should propagate down the stack,
		// and cli.Execute should return, with the context.Canceled error.
		cancelFn()

		// But... in theory the main goroutine could be blocked on something.
		// So, we give it only so long, although a driver can use grace to ask
		// for more. A second interrupt means that the user is really serious
		// about exiting.
		stopErr := grace.Wait(stopCh)
		printed := make(chan struct{})
		go func() {
			defer close(printed)
			cli.PrintError(ctx, nil, stopErr)
		}()
		select {
		case <-printed:
		case <-time.After(time.Second):
			// Nothing is reading stderr. That must not keep sq from exiting.
		}
		os.Exit(1)
	}()

	err = execute(ctx, grace, os.Stdin, os.Stdout, os.Stderr, os.Args[1:])
}

// execute is cli.Execute, except in a test of the shutdown.
var execute = cli.Execute
