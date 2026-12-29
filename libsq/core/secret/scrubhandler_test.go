package secret_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/slogtest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/devlog"
	"github.com/neilotoole/sq/libsq/core/secret"
)

// handlerPW has a quote, so that both log formats escape it.
const handlerPW = `hun"ter2`

// logFormats has a func that returns a new handler for each log format.
var logFormats = map[string]func(buf *bytes.Buffer) slog.Handler{
	"text": func(buf *bytes.Buffer) slog.Handler { return devlog.NewHandler(buf, slog.LevelDebug) },
	"json": func(buf *bytes.Buffer) slog.Handler {
		return slog.NewJSONHandler(buf, &slog.HandlerOptions{AddSource: true})
	},
}

func newScrubber(values ...string) *secret.Scrubber {
	s := &secret.Scrubber{}
	s.Add(values...)
	return s
}

// handlerArgs returns lists of log args that each have handlerPW in them.
func handlerArgs() [][]any {
	const pw = handlerPW
	err := errz.Wrap(errors.New("bad "+pw), "open")
	return [][]any{
		{"k", pw},
		{"k", "x " + pw + " y"},
		{"k", []byte(pw)},
		{"err", err},
		{"err", errors.New(pw)},
		{"err", errz.Combine(err, errors.New(pw))},
		{"k", []string{"a", pw}},
		{"k", []error{err}},
		{"k", map[string]string{"a": pw}},
		{"k", struct{ A string }{pw}},
		{"k", &struct{ A string }{pw}},
		{slog.Group("g2", "k", pw, "n", 1)},
		{"resp", &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Echo": {pw}}}},
	}
}

func TestScrubber_Handler(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(handlerPW))

	for format, newHandler := range logFormats {
		for i, args := range handlerArgs() {
			for name, logTo := range map[string]func(log *slog.Logger){
				"record": func(log *slog.Logger) { log.Info("m", args...) },
				"with":   func(log *slog.Logger) { log.With(args...).Info("m") },
				"group":  func(log *slog.Logger) { log.WithGroup("g").With(args...).Info("m") },
			} {
				t.Run(fmt.Sprintf("%s/%d/%s", format, i, name), func(t *testing.T) {
					buf := &bytes.Buffer{}
					logTo(slog.New(newScrubber(handlerPW).Handler(newHandler(buf))))
					require.Contains(t, buf.String(), "xxxxx")
					require.NotContains(t, buf.String(), "ter2")
					require.NotContains(t, buf.String(), encoded)
				})
			}
		}
	}
}

func TestScrubber_Handler_Message(t *testing.T) {
	for format, newHandler := range logFormats {
		t.Run(format, func(t *testing.T) {
			buf := &bytes.Buffer{}
			slog.New(newScrubber(handlerPW).Handler(newHandler(buf))).Info("open " + handlerPW)
			require.Contains(t, buf.String(), "open xxxxx")
			require.NotContains(t, buf.String(), "ter2")
		})
	}
}

// TestScrubber_Handler_Stack verifies that the text format still finds a stack trace, and that
// only the error's message is changed in it.
func TestScrubber_Handler_Stack(t *testing.T) {
	err := errz.Wrap(errors.New("bad "+handlerPW), "open")

	for _, stack := range []any{errz.Stacks(err), errz.LastStack(err)} {
		t.Run(fmt.Sprintf("%T", stack), func(t *testing.T) {
			buf := &bytes.Buffer{}
			slog.New(newScrubber(handlerPW).Handler(logFormats["text"](buf))).Info("m", "stack", stack)
			require.Contains(t, buf.String(), "open: bad xxxxx")
			require.Contains(t, buf.String(), "*errz.errz: *errors.errorString")
			require.Contains(t, buf.String(), "TestScrubber_Handler_Stack")
			require.Contains(t, buf.String(), "scrubhandler_test.go:")
			require.NotContains(t, buf.String(), "ter2")
		})
	}
	require.EqualError(t, errz.LastStack(err).Error, "open: bad "+handlerPW, "the error itself must not change")
}

// logJSON returns the attributes that the JSON format writes for args, with handlerPW masked.
func logJSON(t *testing.T, args ...any) map[string]any {
	t.Helper()
	buf := &bytes.Buffer{}
	slog.New(newScrubber(handlerPW).Handler(slog.NewJSONHandler(buf, nil))).Info("m", args...)
	require.NotContains(t, buf.String(), "ter2")

	var got map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	for _, key := range []string{slog.TimeKey, slog.LevelKey, slog.MessageKey} {
		delete(got, key)
	}
	return got
}

type (
	// nested prints as the address of its field in text, and as the field's value in JSON.
	nested struct{ P *inner }
	inner  struct{ A, B string }
	// jsonErr can't be encoded as JSON, and the error quotes it.
	jsonErr struct{ s string }
	// jsonPanic panics when it's encoded as JSON.
	jsonPanic struct{ s string }
	// nilPanicError is an error that panics if it's nil. Don't use a type that dereferences the nil
	// pointer instead: on Windows, recovering from that can crash the test binary, because of a Go
	// bug (https://github.com/golang/go/issues/81238).
	nilPanicError struct{}
	// lazy is a slog.LogValuer.
	lazy struct{ v any }
	// fickle is a slog.LogValuer that returns another value the second time.
	fickle struct{ vals []string }
)

func (j *jsonErr) String() string { return "jsonErr" }

func (j *jsonErr) MarshalJSON() ([]byte, error) { return nil, errors.New("bad " + j.s) }

func (j *jsonPanic) String() string { return "jsonPanic" }

func (j *jsonPanic) MarshalJSON() ([]byte, error) { panic("bad " + j.s) }

func (e *nilPanicError) Error() string {
	if e == nil {
		panic("nil error")
	}
	return "nilPanicError"
}

func (l lazy) LogValue() slog.Value { return slog.AnyValue(l.v) }

func (f *fickle) LogValue() slog.Value {
	val := f.vals[0]
	f.vals = f.vals[1:]
	return slog.StringValue(val)
}

func TestScrubber_Handler_Values(t *testing.T) {
	const pw = handlerPW
	pgErr := &pgconn.PgError{Severity: "ERROR", Message: "clean", Code: "42601", Detail: "near " + pw}
	require.NotContains(t, pgErr.Error(), pw)

	testCases := []struct {
		name string
		arg  any
		want any
	}{
		{"string list", []string{"a", pw}, []any{"a", "xxxxx"}},
		{"error", pgErr, "ERROR: clean (SQLSTATE 42601)"},
		{"error list", []error{errors.New("a"), nil, errors.New(pw)}, []any{"a", nil, "xxxxx"}},
		// In a list, JSON has an error's fields.
		{"error list, secret in field", []error{pgErr}, []any{"ERROR: clean (SQLSTATE 42601)"}},
		// The rest of the text is as the JSON handler writes it, without HTML escapes.
		{"only in JSON", nested{&inner{"a<b", pw}}, `{"P":{"A":"a<b","B":"xxxxx"}}`},
		{"LogValuer", lazy{lazy{pw}}, "xxxxx"},
		{"LogValuer called once", &fickle{[]string{"clean", pw}}, "clean"},
		{"LogValuer with a struct", lazy{struct{ A string }{pw}}, "{xxxxx}"},
		{"nested groups", slog.GroupValue(slog.Group("a", "b", pw, "n", 1)), map[string]any{
			"a": map[string]any{"b": "xxxxx", "n": 1.0},
		}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, map[string]any{"k": tc.want}, logJSON(t, "k", tc.arg))
		})
	}

	got := logJSON(t, "err", errz.Combine(errors.New("a"), errors.New(pw)))
	require.Equal(t, []any{"a", "xxxxx"}, got["err"].(map[string]any)["errors"])

	got = logJSON(t, "resp", &http.Response{
		StatusCode: http.StatusTeapot,
		Header:     http.Header{"X-Echo": {"a", pw}},
		Trailer:    http.Header{"X-Trail": {pw}},
	})
	resp := got["resp"].(map[string]any)
	require.InDelta(t, http.StatusTeapot, resp["StatusCode"], 0)
	require.Equal(t, map[string]any{"X-Echo": []any{"a", "xxxxx"}}, resp["Header"])
	require.Equal(t, map[string]any{"X-Trail": []any{"xxxxx"}}, resp["Trailer"])

	// The JSON handler writes the text of an encoding error or a panic.
	require.Contains(t, logJSON(t, "k", &jsonErr{pw})["k"], "bad xxxxx")
	require.Contains(t, logJSON(t, "k", &jsonPanic{pw})["k"], "bad xxxxx")
}

// TestScrubber_Handler_Unchanged verifies that a record with no secret in it is written as it is
// without the scrubber.
func TestScrubber_Handler_Unchanged(t *testing.T) {
	err := errz.Wrap(errors.New("bad"), "open")
	var nilErr *nilPanicError
	var nilResp *http.Response

	argLists := append(handlerArgs(),
		[]any{"n", 1, "nil", nil, "st", (*errz.StackTrace)(nil)},
		[]any{"n", 1.5, "b", true, "d", time.Second, "t", time.Unix(0, 0), "u", uint(1)},
		[]any{"lvl", slog.LevelWarn, "src", &slog.Source{Function: "f", File: "a/b.go", Line: 1}},
		[]any{"empty", []string{}, "nil_strs", []string(nil), "nil_errs", []error(nil), "nil_bytes", []byte(nil)},
		[]any{"nil_stacks", []*errz.StackTrace(nil), "nil_resp", nilResp},
		[]any{"errs", []error{errors.New("a"), nil}, "nested", nested{&inner{"a<b", "c"}}},
		[]any{"", nil, slog.Group("empty"), slog.Group("", "inline", 1), "lazy", lazy{slog.GroupValue()}},
		[]any{"bad", &jsonErr{"a"}, "panics", &jsonPanic{"a"}, "nil_err", error(nilErr)},
		[]any{"resp", &http.Response{StatusCode: http.StatusOK}},
	)
	recordOnly := [][]any{{"stack", errz.Stacks(err)}, {"stack", errz.LastStack(err)}}
	for _, key := range []string{"error", "stack"} {
		argLists = append(argLists, []any{key, err}, []any{key, lazy{&http.Response{StatusCode: http.StatusOK}}})
	}

	pc, _, _, _ := runtime.Caller(0)
	newRecord := func() slog.Record {
		return slog.NewRecord(time.Unix(1e9, 0), slog.LevelWarn, "m", pc)
	}
	// These write a record to h, with args on the record or on the handler.
	onRecord := func(h slog.Handler, args []any) error {
		rec := newRecord()
		rec.Add(args...)
		return h.Handle(t.Context(), rec)
	}
	onHandler := func(h slog.Handler, args []any) error {
		return slog.New(h).With(args...).WithGroup("g").With(args...).Handler().Handle(t.Context(), newRecord())
	}

	for format, newHandler := range logFormats {
		requireSame := func(t *testing.T, write func(h slog.Handler, args []any) error, args []any) {
			t.Helper()
			want := &bytes.Buffer{}
			require.NoError(t, write(newHandler(want), args))
			for _, s := range []*secret.Scrubber{nil, newScrubber(), newScrubber("s3cretpass", "zz9")} {
				got := &bytes.Buffer{}
				require.NoError(t, write(s.Handler(newHandler(got)), args))
				require.Equal(t, want.String(), got.String())
			}
		}
		for i, args := range argLists {
			t.Run(fmt.Sprintf("%s/%d", format, i), func(t *testing.T) {
				requireSame(t, onRecord, args)
				requireSame(t, onHandler, args)
			})
		}
		for i, args := range recordOnly {
			t.Run(fmt.Sprintf("%s/stack/%d", format, i), func(t *testing.T) {
				requireSame(t, onRecord, args)
			})
		}
	}
}

// TestScrubber_Handler_Layout verifies that the only change to these is the mask.
func TestScrubber_Handler_Layout(t *testing.T) {
	argLists := func(text string) [][]any {
		err := errors.New("bad " + text)
		return [][]any{
			{"k", text},
			{"error", err},
			{"error", errz.Wrap(err, "open")},
			{"error", errz.Combine(err, err)},
			{"error", lazy{text}},
			{"k", []string{"a", text}},
			{slog.Group("g", "error", errz.Err(err), "k", text)},
			{"resp", &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Echo": {text}}}},
		}
	}

	masked := argLists("xxxxx")
	for format, newHandler := range logFormats {
		for i, args := range argLists(handlerPW) {
			t.Run(fmt.Sprintf("%s/%d", format, i), func(t *testing.T) {
				got, want := &bytes.Buffer{}, &bytes.Buffer{}
				gotRec, wantRec := slog.NewRecord(time.Time{}, 0, "m", 0), slog.NewRecord(time.Time{}, 0, "m", 0)
				gotRec.Add(args...)
				wantRec.Add(masked[i]...)
				require.NoError(t, newScrubber(handlerPW).Handler(newHandler(got)).Handle(t.Context(), gotRec))
				require.NoError(t, newHandler(want).Handle(t.Context(), wantRec))
				require.Equal(t, want.String(), got.String())
			})
		}
	}
}

// keepHandler keeps each record, and the attributes given to WithAttrs.
type keepHandler struct {
	recs  *[]slog.Record
	attrs *[]slog.Attr
}

func newKeepHandler() keepHandler { return keepHandler{&[]slog.Record{}, &[]slog.Attr{}} }

func (h keepHandler) Enabled(_ context.Context, lvl slog.Level) bool { return lvl >= slog.LevelInfo }

func (h keepHandler) Handle(_ context.Context, rec slog.Record) error {
	*h.recs = append(*h.recs, rec)
	return nil
}

func (h keepHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	*h.attrs = append(*h.attrs, attrs...)
	return h
}

func (h keepHandler) WithGroup(string) slog.Handler { return h }

// attrsOf returns the attributes of rec.
func attrsOf(rec slog.Record) []slog.Attr {
	var attrs []slog.Attr
	rec.Attrs(func(a slog.Attr) bool {
		attrs = append(attrs, a)
		return true
	})
	return attrs
}

func TestScrubber_Handler_LeftAsIs(t *testing.T) {
	const pw = "hunter2"
	ctx := t.Context()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+pw+".com", nil)
	require.NoError(t, err)

	// These have the secret in their text, but the handlers have their own way to write them.
	for _, val := range []any{nil, req, slog.LevelWarn, &slog.Source{File: pw}} {
		keep := newKeepHandler()
		slog.New(newScrubber(pw, "WARN", "null", "nil").Handler(keep)).Info("m", "k", val)
		require.Equal(t, val, attrsOf((*keep.recs)[0])[0].Value.Any())
	}

	// With no values to mask, not even a LogValuer is resolved.
	keep := newKeepHandler()
	slog.New(newScrubber().Handler(keep)).With("k", lazy{1}).Info("m", "k", lazy{1})
	require.Equal(t, lazy{1}, attrsOf((*keep.recs)[0])[0].Value.Any())
	require.Equal(t, lazy{1}, (*keep.attrs)[0].Value.Any())
}

// TestScrubber_Handler_Contract tests the parts of the slog.Handler contract that slogtest doesn't.
func TestScrubber_Handler_Contract(t *testing.T) {
	for name, s := range map[string]*secret.Scrubber{"empty": newScrubber(), "value": newScrubber("s3cretpass")} {
		t.Run(name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			require.NoError(t, slogtest.TestHandler(s.Handler(slog.NewJSONHandler(buf, nil)), func() []map[string]any {
				var recs []map[string]any
				for line := range strings.Lines(buf.String()) {
					var rec map[string]any
					require.NoError(t, json.Unmarshal([]byte(line), &rec))
					recs = append(recs, rec)
				}
				return recs
			}))
		})
	}

	ctx, keep := t.Context(), newKeepHandler()
	h := newScrubber(handlerPW).Handler(keep)
	require.False(t, h.Enabled(ctx, slog.LevelDebug))
	require.True(t, h.Enabled(ctx, slog.LevelInfo))
	require.Same(t, h, h.WithAttrs(nil))
	require.Same(t, h, h.WithGroup(""))

	// Records that the next handler keeps don't share attributes. A slog.Record has room for five,
	// and then allocates.
	log := slog.New(h)
	log.Info("a", "1", 1, "2", 2, "3", 3, "4", 4, "5", 5, "6", handlerPW)
	log.Warn("b", "1", 1, "2", 2, "3", 3, "4", 4, "5", 5, "6", 7)
	require.Len(t, *keep.recs, 2)
	require.Equal(t, "xxxxx", attrsOf((*keep.recs)[0])[5].Value.String())
	require.Equal(t, int64(7), attrsOf((*keep.recs)[1])[5].Value.Int64())
}

// TestScrubber_Handler_AddLater verifies that a value is masked from when it's added, but not in
// attributes that the logger already has.
func TestScrubber_Handler_AddLater(t *testing.T) {
	buf := &bytes.Buffer{}
	s := newScrubber()
	log := slog.New(s.Handler(slog.NewJSONHandler(buf, nil))).With("before", "hunter2pass")
	s.Add("hunter2pass")
	log.With("after", "hunter2pass").Info("m", "k", "hunter2pass")
	require.Contains(t, buf.String(), `"before":"hunter2pass","after":"xxxxx","k":"xxxxx"`)
}

// TestScrubber_Handler_CallersValues verifies that the caller's values aren't changed, also when
// many goroutines log them at once.
func TestScrubber_Handler_CallersValues(t *testing.T) {
	const pw = handlerPW
	group := []slog.Attr{slog.String("a", pw), slog.Any("b", []string{pw})}
	strs, errs := []string{pw}, []error{errors.New(pw)}
	resp := &http.Response{Header: http.Header{"X-Echo": {pw}}, Trailer: http.Header{"X-Trail": {pw}}}
	stacks := errz.Stacks(errz.New(pw))
	with := []slog.Attr{slog.String("w", pw)}

	for format, newHandler := range logFormats {
		t.Run(format, func(t *testing.T) {
			buf := &bytes.Buffer{}
			s := newScrubber(pw)
			log := slog.New(s.Handler(newHandler(buf)).WithAttrs(with))

			var wg sync.WaitGroup
			for i := range 20 {
				wg.Go(func() {
					s.Add(fmt.Sprintf("another%d", i))
					log.Info("logged "+pw, "g", slog.GroupValue(group...), "strs", strs, "errs", errs,
						"resp", resp, "stack", stacks)
				})
			}
			wg.Wait()
			require.NotContains(t, buf.String(), "ter2")
			require.Equal(t, 20, strings.Count(buf.String(), "logged xxxxx"))
		})
	}

	require.Equal(t, []slog.Attr{slog.String("a", pw), slog.Any("b", []string{pw})}, group)
	require.Equal(t, []slog.Attr{slog.String("w", pw)}, with)
	require.Equal(t, []string{pw}, strs)
	require.Equal(t, []error{errors.New(pw)}, errs)
	require.Equal(t, http.Header{"X-Echo": {pw}}, resp.Header)
	require.Equal(t, http.Header{"X-Trail": {pw}}, resp.Trailer)
	require.Equal(t, pw, stacks[0].Message())
}
