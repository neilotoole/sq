package errz_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

func TestErrEmpty(t *testing.T) {
	err := errz.New("")
	gotMsg := err.Error()
	require.Equal(t, "", gotMsg)
	gotCause := errz.UnwrapChain(err)
	require.NotNil(t, gotCause)
}

func TestErrorf(t *testing.T) {
	err := errz.Errorf("hello %s", "world")
	require.Equal(t, "hello world", err.Error())
	chain := errz.Chain(err)
	require.Len(t, chain, 1)

	// Use a variable format string to prevent go vet's printf analyzer from
	// reporting a false positive. Go 1.26 vet only recognizes fmt.Errorf as
	// supporting %w, but errz.Errorf handles it via strings.Contains.
	wrapFmt := "wrap %w"
	err2 := errz.Errorf(wrapFmt, err)
	require.Equal(t, "wrap hello world", err2.Error())
	chain2 := errz.Chain(err2)

	// chain2 should have length 3:
	// - the original "hello world";
	// - the wrapping error from fmt.Errorf to handle the %w verb;
	// - the final outer wrapper that errz.Errorf added to the fmt.Errorf error.
	require.Len(t, chain2, 3)
}

func TestUnwrapChain(t *testing.T) {
	var originalErr error = &customError{msg: "huzzah"}

	err := errz.Wrap(errz.Wrap(originalErr, "wrap1"), "wrap2")
	require.Equal(t, "wrap2: wrap1: huzzah", err.Error())

	var gotCustomErr *customError
	require.True(t, errors.As(err, &gotCustomErr))
	require.Equal(t, "huzzah", gotCustomErr.msg)

	gotUnwrap := errz.UnwrapChain(err)
	require.Equal(t, *originalErr.(*customError), *gotUnwrap.(*customError)) //nolint:errorlint
}

type customError struct {
	msg string
}

func (e *customError) Error() string {
	return e.msg
}

func TestLogValue(t *testing.T) {
	log := lgt.New(t)
	nakedErr := sql.ErrNoRows

	log.Debug("naked", "err", nakedErr)

	zErr := errz.Err(nakedErr)
	log.Debug("via errz.Err", "err", zErr)

	wrapErr := errz.Wrap(nakedErr, "wrap me")
	log.Debug("via errz.Wrap", "err", wrapErr)
}

func TestHas(t *testing.T) {
	_, err := os.Open(stringz.Uniq32() + "-non-existing")
	require.Error(t, err)
	t.Logf("err: %T %v", err, err)

	got := errz.Has[*fs.PathError](err)
	require.True(t, got)

	got = errz.Has[*url.Error](err)
	require.False(t, got)

	got = errz.Has[*url.Error](nil)
	require.False(t, got)
}

func TestAs(t *testing.T) {
	fp := stringz.Uniq32() + "-non-existing"
	_, err := os.Open(fp)
	require.Error(t, err)
	t.Logf("err: %T %v", err, err)

	pathErr, ok := errz.As[*fs.PathError](err)
	require.True(t, ok)
	require.NotNil(t, pathErr)
	require.Equal(t, fp, pathErr.Path)
}

func TestIs(t *testing.T) {
	err := errz.Wrap(sql.ErrNoRows, "wrap")
	require.Equal(t, "wrap: "+sql.ErrNoRows.Error(), err.Error())
	require.True(t, errors.Is(err, sql.ErrNoRows))
}

func TestStackTrace(t *testing.T) {
	e1 := errz.New("inner")
	e2 := errz.Wrap(e1, "wrap")

	gotStacks := errz.Stacks(e2)
	require.Len(t, gotStacks, 2)

	gotFinalStack := errz.LastStack(e2)
	require.NotNil(t, gotFinalStack)
	require.Equal(t, gotStacks[len(gotStacks)-1], gotFinalStack)
}

func TestOptSkip(t *testing.T) {
	err := errz.Wrap(errz.New("inner"), "wrap1")
	chain := errz.Chain(err)
	require.Len(t, chain, 2)

	errSkip0 := errz.Err(err, errz.Skip(0))
	errSkip1 := errz.Err(err, errz.Skip(1))
	errSkip2 := errz.Err(err, errz.Skip(2))

	require.NotNil(t, errSkip0)
	require.NotNil(t, errSkip1)
	require.NotNil(t, errSkip2)
	stacks1 := errz.Stacks(errSkip1)
	require.Len(t, stacks1[0].Frames, 2)
}

type FooError struct {
	msg string
}

func (e *FooError) Error() string {
	return e.msg
}

func NewFooError(msg string) error {
	return errz.Err(&FooError{msg: msg}, errz.Skip(1))
}

func TestFooError(t *testing.T) {
	err := NewFooError("bah")
	t.Logf("err: %v", err)
	stacks := errz.Stacks(err)
	require.Len(t, stacks, 1)
	st := stacks[0]
	t.Logf("\n%+v", st.Frames)
}

func TestFromChan(t *testing.T) {
	errCh := make(chan error, 5)

	got := errz.Drain(errCh)
	require.Nil(t, got)

	err0 := errors.New("zero")
	errCh <- err0
	got = errz.Drain(errCh)
	require.NotNil(t, got)
	require.Equal(t, "zero", got.Error())

	err1 := errors.New("one")
	err2 := errors.New("two")

	errCh <- err1
	errCh <- err2

	got = errz.Drain(errCh)
	require.NotNil(t, got)
	errParts := errz.Errors(got)
	require.Len(t, errParts, 2)
	require.Equal(t, "one; two", got.Error())
	require.Equal(t, "one", errParts[0].Error())
	require.Equal(t, "two", errParts[1].Error())

	close(errCh)

	got = errz.Drain(errCh)
	require.Nil(t, got)

	got = errz.Drain(errCh)
	require.Nil(t, got)
}

// TestJoinedErrorsMessage codifies the fact that errz multi-errors, via
// [errz.Combine] and [errz.Append],  use "; " (semicolon and space) as the
// error string separator, whereas stdlib multi-errors, via [errors.Join], use
// "\n" (newline) as the separator.
func TestJoinedErrorsMessage(t *testing.T) {
	err0 := errors.New("zero")
	err1 := errors.New("one")
	err2 := errors.New("two")

	stdlibErr := errors.Join(err0, err1, err2)
	require.Equal(t, "zero\none\ntwo", stdlibErr.Error())

	errzCombineErr := errz.Combine(err0, err1, err2)
	require.Equal(t, "zero; one; two", errzCombineErr.Error())

	errzAppendErr := errz.Append(err0, errz.Append(err1, err2))
	require.Equal(t, "zero; one; two", errzAppendErr.Error())
}

//nolint:lll
func TestSprintTreeTypes(t *testing.T) {
	err := errz.Wrap(errz.Wrap(errz.New("inner"), "wrap1"), "")
	require.Equal(t, "wrap1: inner", err.Error())

	got := errz.SprintTreeTypes(err)
	require.Equal(t, "*errz.errz: *errz.errz: *errz.errz", got)

	me := errz.Combine(context.DeadlineExceeded, err, sql.ErrNoRows)
	err = errz.Wrap(me, "wrap3")
	got = errz.SprintTreeTypes(err)

	require.Equal(t, "*errz.errz: *errz.multiErr[context.deadlineExceededError, *errz.errz: *errz.errz: *errz.errz, *errors.errorString]", got)
}

func TestIsErrContext(t *testing.T) {
	var err error
	require.False(t, errz.IsErrContext(err))
	err = errz.New("nope")
	require.False(t, errz.IsErrContext(err))

	require.True(t, errz.IsErrContext(context.DeadlineExceeded))
	require.True(t, errz.IsErrContext(context.Canceled))
	require.True(t, errz.IsErrContext(fmt.Errorf("wrap: %w", context.DeadlineExceeded)))

	require.True(t, errz.IsErrContext(context.Canceled))
	require.True(t, errz.IsErrContext(errz.Err(context.Canceled)))
	require.True(t, errz.IsErrContext(fmt.Errorf("wrap: %w", context.Canceled)))
}

func TestWithExitCode(t *testing.T) {
	got := errz.WithExitCode(nil, 1)
	require.Nil(t, got)

	err := errz.New("nope")
	require.Equal(t, -1, errz.ExitCode(err))

	err = errz.WithExitCode(err, 2)
	require.Equal(t, 2, errz.ExitCode(err))

	err = errz.WithExitCode(errz.ErrNoMsg, 3)
	require.Equal(t, 3, errz.ExitCode(err))
	require.True(t, errors.Is(err, errz.ErrNoMsg))
}

func TestWithHuman(t *testing.T) {
	require.Nil(t, errz.WithHuman(nil, "msg"))

	base := errz.New("long diagnostic dump")
	require.Same(t, base, errz.WithHuman(base, ""),
		"empty human message must return err unchanged")

	got := errz.WithHuman(base, "short form")
	require.Equal(t, "long diagnostic dump", got.Error(),
		"Error() must be unchanged by WithHuman")
	require.True(t, errors.Is(got, base),
		"chain must remain intact through WithHuman")

	var hr errz.HumanReadable
	require.True(t, errors.As(got, &hr))
	require.Equal(t, "short form", hr.HumanError())
}

// TestWithHuman_Fidelity verifies that attaching a human message does
// not degrade verbose rendering or stack collection.
func TestWithHuman_Fidelity(t *testing.T) {
	base := errz.Wrap(errz.New("root cause"), "context")
	got := errz.WithHuman(base, "short form")

	// %+v must delegate to the wrapped error: identical rendering,
	// including stack frames.
	verbose := fmt.Sprintf("%+v", got)
	require.Equal(t, fmt.Sprintf("%+v", base), verbose,
		"Format must delegate to the wrapped error")
	require.Contains(t, verbose, ".go:",
		"verbose rendering must include stack frames from the wrapped chain")

	// Stack collection must see through the wrapper without duplicating.
	require.Equal(t, len(errz.Stacks(base)), len(errz.Stacks(got)),
		"WithHuman must neither hide nor duplicate stacks")
	require.NotNil(t, errz.LastStack(got),
		"LastStack must walk through the wrapper")
}

func TestHumanMessage(t *testing.T) {
	require.Empty(t, errz.HumanMessage(nil))
	require.Equal(t, "plain", errz.HumanMessage(errz.New("plain")))
	err := errz.WithHuman(errz.New("long diagnostic"), "short form")
	require.Equal(t, "short form", errz.HumanMessage(err))
}

func TestStackTrace_MapMessage(t *testing.T) {
	require.Nil(t, (*errz.StackTrace)(nil).MapMessage(strings.ToUpper))
	require.Empty(t, (*errz.StackTrace)(nil).Message())
	require.Empty(t, (&errz.StackTrace{}).Message())

	st := errz.LastStack(errz.New("oops"))
	require.Equal(t, "oops", st.Message())

	got := st.MapMessage(strings.ToUpper)
	require.Equal(t, "OOPS", got.Message())
	require.Same(t, st.Error, got.Error)
	require.Equal(t, st.Frames, got.Frames)
	require.Equal(t, "oops", st.Message(), "st itself must not change")

	// An empty message isn't the same as no change.
	require.Empty(t, got.MapMessage(func(string) string { return "" }).Message())
}
