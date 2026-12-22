//go:build !windows

package termz

import (
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// probeMu serializes background queries within the process: two queries
// interleaving on one terminal could save each other's raw state and leave
// the terminal raw.
var probeMu sync.Mutex

// DetectBackground queries the terminal for its background color (OSC 11,
// then DA1), and classifies it as light or dark by perceived lightness (CIE
// L* of 50 or more is light). It talks to the controlling terminal
// (/dev/tty) directly, not stdin, which is often piped data.
//
// The caller decides whether detection should run at all (see the theme
// design: stdout must be a terminal, not during shell completion, and so
// on). DetectBackground itself skips the query, falling back to COLORFGBG
// and then dark, if there's no controlling terminal, sq isn't in the
// terminal's foreground process group (writing to the terminal from a
// background job raises SIGTTOU), or input is already pending on the
// terminal (typeahead would be read and lost). Pending input is checked in
// raw mode, so a partly typed line counts. The terminal is restored on every
// exit path.
//
// The terminal is read and written without blocking, so the query never
// outlasts timeout, even if another process reads the terminal at the same
// time. If the user presses Ctrl-C, Ctrl-Z or Ctrl-\ while the terminal is in
// raw mode, the terminal is restored and the matching signal is raised. If
// SIGINT, SIGTERM or SIGHUP arrives during the query, the terminal is
// restored; the signal is also delivered to sq's own handlers, so it isn't
// raised again. SIGQUIT, which sq doesn't handle, is raised again after the
// terminal is restored, so it still ends the process.
func DetectBackground(timeout time.Duration) Background {
	probeMu.Lock()
	defer probeMu.Unlock()

	deadline := time.Now().Add(timeout)
	skip := func(reason string, err error) Background {
		bg := FallbackBackground(os.Getenv)
		bg.Skipped, bg.Err = reason, err
		return bg
	}

	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return skip("no controlling terminal", nil)
	}
	defer func() { _ = tty.Close() }()

	// Fd puts the file in blocking mode; set our own file description to
	// non-blocking afterward. It's a separate open of /dev/tty, so stdin's
	// mode is unaffected.
	fd := int(tty.Fd())
	if err = unix.SetNonblock(fd, true); err != nil {
		return skip("can't make the terminal non-blocking", err)
	}

	if pgrp, pgrpErr := unix.IoctlGetInt(fd, unix.TIOCGPGRP); pgrpErr != nil || pgrp != unix.Getpgrp() {
		return skip("not in the terminal's foreground process group", nil)
	}

	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return skip("can't put the terminal in raw mode", err)
	}

	var restoreOnce sync.Once
	restore := func() {
		restoreOnce.Do(func() { _ = term.Restore(fd, oldState) })
	}
	defer restore()

	if pending, pendErr := inputPending(fd); pendErr != nil || pending {
		// Restoring the terminal keeps the pending input for the shell.
		return skip("input is pending on the terminal", pendErr)
	}

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	done := make(chan struct{})
	defer func() {
		signal.Stop(sigs)
		close(done)
	}()
	go func() {
		select {
		case sig := <-sigs:
			restore()
			signal.Stop(sigs)
			if sig == syscall.SIGQUIT {
				_ = syscall.Kill(os.Getpid(), syscall.SIGQUIT)
			}
		case <-done:
		}
	}()

	bg, interrupt := queryBackground(&unixTTY{fd: fd}, deadline)
	if interrupt != 0 {
		restore()
		// Stop listening first, so the raised signal goes only to sq's own
		// handlers, not back to the goroutine above.
		signal.Stop(sigs)
		raiseForKey(interrupt)
		fb := FallbackBackground(os.Getenv)
		fb.Err = errInterrupted
		return fb
	}

	if bg.Err != nil || bg.TimedOut {
		fb := FallbackBackground(os.Getenv)
		fb.Reply, fb.Err, fb.TimedOut, fb.Latency = bg.Reply, bg.Err, bg.TimedOut, bg.Latency
		return fb
	}
	return bg
}

// raiseForKey raises the signal for an interrupt key read in raw mode.
func raiseForKey(key byte) {
	sig := syscall.SIGINT
	switch key {
	case 0x1a:
		sig = syscall.SIGTSTP
	case 0x1c:
		sig = syscall.SIGQUIT
	}
	_ = syscall.Kill(os.Getpid(), sig)
}

// inputPending returns true if input is waiting to be read on fd. It uses
// select with a zero timeout: poll doesn't work on terminal devices on
// macOS.
func inputPending(fd int) (bool, error) {
	var set unix.FdSet
	set.Set(fd)
	n, err := unix.Select(fd+1, &set, nil, nil, &unix.Timeval{})
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// unixTTY implements ttyIO for a terminal device opened non-blocking.
type unixTTY struct {
	fd int
}

// Write writes p, retrying while the terminal isn't ready, until p is
// written. Without a deadline of its own, it gives up after a short wait.
func (t *unixTTY) Write(p []byte) (int, error) {
	deadline := time.Now().Add(BackgroundTimeout)
	var total int
	for len(p) > 0 {
		n, err := unix.Write(t.fd, p)
		if n > 0 {
			total += n
			p = p[n:]
		}
		switch {
		case err == nil:
		case errors.Is(err, unix.EAGAIN), errors.Is(err, unix.EINTR):
			if !time.Now().Before(deadline) {
				return total, err
			}
			time.Sleep(time.Millisecond)
		default:
			return total, err
		}
	}
	return total, nil
}

// ReadUntil waits for input with select, until deadline, then reads what's
// available. The read doesn't block: if another reader took the input first,
// it waits again.
func (t *unixTTY) ReadUntil(p []byte, deadline time.Time) (int, error) {
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, nil
		}
		var set unix.FdSet
		set.Set(t.fd)
		tv := unix.NsecToTimeval(remaining.Nanoseconds())
		n, err := unix.Select(t.fd+1, &set, nil, nil, &tv)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return 0, err
		}
		if n == 0 {
			return 0, nil
		}
		n, err = unix.Read(t.fd, p)
		switch {
		case err == nil:
			return max(n, 0), nil
		case errors.Is(err, unix.EAGAIN), errors.Is(err, unix.EINTR):
			continue
		default:
			return 0, err
		}
	}
}
