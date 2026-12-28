package secret

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Handler returns a handler that passes each record to h, with its message and attributes scrubbed.
// A secret added later is masked in later records, but not in attributes that Logger.With already
// has.
func (s *Scrubber) Handler(h slog.Handler) slog.Handler {
	return &scrubHandler{next: h, scrubber: s}
}

var _ slog.Handler = (*scrubHandler)(nil)

// scrubHandler implements slog.Handler. See Scrubber.Handler.
type scrubHandler struct {
	next     slog.Handler
	scrubber *Scrubber
}

// Enabled implements slog.Handler.
func (h *scrubHandler) Enabled(ctx context.Context, lvl slog.Level) bool {
	return h.next.Enabled(ctx, lvl)
}

// Handle implements slog.Handler.
func (h *scrubHandler) Handle(ctx context.Context, rec slog.Record) error {
	if h.scrubber.isEmpty() {
		return h.next.Handle(ctx, rec)
	}

	out := slog.NewRecord(rec.Time, rec.Level, h.scrubber.Scrub(rec.Message), rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(h.scrubber.scrubAttr(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

// WithAttrs implements slog.Handler.
func (h *scrubHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	if !h.scrubber.isEmpty() {
		attrs = h.scrubber.scrubAttrs(attrs)
	}
	return &scrubHandler{next: h.next.WithAttrs(attrs), scrubber: h.scrubber}
}

// WithGroup implements slog.Handler.
func (h *scrubHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return &scrubHandler{next: h.next.WithGroup(name), scrubber: h.scrubber}
}

// isEmpty returns true if s has no values to mask.
func (s *Scrubber) isEmpty() bool {
	if s == nil {
		return true
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.forms) == 0
}

// scrubAttrs returns a copy of attrs with each value scrubbed.
func (s *Scrubber) scrubAttrs(attrs []slog.Attr) []slog.Attr {
	out := make([]slog.Attr, len(attrs))
	for i := range attrs {
		out[i] = s.scrubAttr(attrs[i])
	}
	return out
}

// scrubAttr returns a with its value scrubbed.
func (s *Scrubber) scrubAttr(a slog.Attr) slog.Attr {
	// A *errz.StackTrace is a slog.LogValuer, but the text handler looks for the type itself.
	if st, ok := a.Value.Any().(*errz.StackTrace); ok {
		a.Value = slog.AnyValue(st.MapMessage(s.Scrub))
		return a
	}

	v := a.Value.Resolve()
	switch v.Kind() { //nolint:exhaustive
	case slog.KindString:
		v = slog.StringValue(s.Scrub(v.String()))
	case slog.KindGroup:
		v = slog.GroupValue(s.scrubAttrs(v.Group())...)
	case slog.KindAny:
		v = s.scrubAny(v)
	default:
	}

	if a.Value.Kind() == slog.KindLogValuer {
		// Keep it a slog.LogValuer: the text handler renames the key of an error, but not of a group,
		// which is what most errors resolve to. Don't keep the original, because calling it again
		// could return a different value.
		v = slog.AnyValue(resolvedValue{v})
	}
	a.Value = v
	return a
}

// resolvedValue is a slog.LogValuer that returns a value that's already resolved.
type resolvedValue struct {
	v slog.Value
}

// LogValue implements slog.LogValuer.
func (r resolvedValue) LogValue() slog.Value { return r.v }

// scrubAny returns v, which has kind slog.KindAny, scrubbed. If there's nothing to mask in v, the
// handlers write the result as they would write v. The value in v is never changed.
func (s *Scrubber) scrubAny(v slog.Value) slog.Value {
	switch x := v.Any().(type) {
	case nil, *http.Request, slog.Level, *slog.Source:
		return v
	case []*errz.StackTrace:
		stacks := slices.Clone(x)
		for i := range stacks {
			stacks[i] = stacks[i].MapMessage(s.Scrub)
		}
		return slog.AnyValue(stacks)
	case *http.Response:
		if x == nil {
			return v
		}
		// The handlers mask the headers and URLs that can have a credential, but any other header
		// can echo one.
		resp := *x
		resp.Header = s.scrubHeader(x.Header)
		resp.Trailer = s.scrubHeader(x.Trailer)
		return slog.AnyValue(&resp)
	case []byte:
		return s.valueOr(v, string(x))
	case []string:
		return slog.AnyValue(s.scrubStrings(x))
	case []error:
		return s.scrubErrors(v, x)
	case error:
		// The handlers write only the message, never the error's fields.
		return s.valueOr(v, textOf(x.Error))
	default:
		// The text format writes this, and the JSON format writes the JSON, which can have more: it
		// follows pointers. For both formats, this reads all of the value, so a type whose state can
		// change while it's logged needs a LogValue method.
		if text := fmt.Sprint(x); s.Scrub(text) != text {
			return slog.StringValue(s.Scrub(text))
		}
		return s.valueOr(v, jsonText(x))
	}
}

// valueOr returns text, scrubbed, or v if there's nothing to mask in text.
func (s *Scrubber) valueOr(v slog.Value, text string) slog.Value {
	if scrubbed := s.Scrub(text); scrubbed != text {
		return slog.StringValue(scrubbed)
	}
	return v
}

// scrubErrors returns the message of each of errs, scrubbed, or v if there's nothing to mask.
func (s *Scrubber) scrubErrors(v slog.Value, errs []error) slog.Value {
	// Unlike with a single error, the JSON format writes the exported fields of errors in a list.
	text := jsonText(errs)
	found := s.Scrub(text) != text

	msgs := make([]any, len(errs)) // Not []string, because an error can be nil.
	for i, err := range errs {
		if err == nil {
			continue
		}
		msg := textOf(err.Error)
		scrubbed := s.Scrub(msg)
		found = found || scrubbed != msg
		msgs[i] = scrubbed
	}
	if !found {
		return v
	}
	return slog.AnyValue(msgs)
}

// scrubStrings returns a copy of a with each element scrubbed, or nil if a is nil.
func (s *Scrubber) scrubStrings(a []string) []string {
	a = slices.Clone(a)
	for i := range a {
		a[i] = s.Scrub(a[i])
	}
	return a
}

// scrubHeader returns a copy of h with each value scrubbed, or nil if h is nil.
func (s *Scrubber) scrubHeader(h http.Header) http.Header {
	h = maps.Clone(h)
	for name, vals := range h {
		h[name] = s.scrubStrings(vals)
	}
	return h
}

// jsonText returns the text that slog.JSONHandler writes for v: its JSON or, if it has none, the
// error.
func jsonText(v any) string {
	return textOf(func() string {
		var sb strings.Builder
		enc := json.NewEncoder(&sb)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return err.Error()
		}
		return strings.TrimSuffix(sb.String(), "\n")
	})
}

// textOf returns the result of fn. The handlers recover from a panic in a value's method, and write
// the panic's text, so textOf returns that.
func textOf(fn func() string) (text string) {
	defer func() {
		if r := recover(); r != nil {
			text = fmt.Sprintf("!PANIC: %v", r)
		}
	}()
	return fn()
}
