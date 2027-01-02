package yamlw

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	goccy "github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
)

var _ output.NewRecordWriterFunc = NewRecordWriter

// NewRecordWriter returns an output.RecordWriter that writes YAML.
func NewRecordWriter(out io.Writer, pr *output.Printing) output.RecordWriter {
	pr = pr.Scoped(theme.ScopeYAML)
	return &recordWriter{
		out: out,
		pr:  pr,
	}
}

type recordWriter struct {
	out        io.Writer
	pr         *output.Printing
	buf        *bytes.Buffer
	enc        *goccy.Encoder
	null       string
	recMeta    record.Meta
	fieldNames []string
	clrs       []*colorz.Style
	byValue    []bool
	keys       []string
	mu         sync.Mutex
}

// recordIndent is the indentation of a record's keys, which follow the "- "
// sequence indicator.
const recordIndent = "  "

// recordKeyString renders node as a key of a record.
func recordKeyString(node ast.Node) string {
	if n, ok := node.(*ast.StringNode); ok {
		// A multiline key cannot use the literal style in a simple mapping.
		quoteScalar(n, strings.ContainsRune(n.Value, '\n'))
	}
	return node.String()
}

// recordValueString renders node as a value of a record. The encoder produces
// each value as a standalone document, so a multiline string must be shifted
// to nest under its key. If forceQuote is true, a string is always quoted.
func recordValueString(node ast.Node, forceQuote bool) string {
	if n, ok := node.(*ast.StringNode); ok {
		quoteScalar(n, forceQuote)
		n.AddColumn(len(recordIndent))
	}
	return node.String()
}

// Open implements output.RecordWriter.
func (w *recordWriter) Open(_ context.Context, recMeta record.Meta) error {
	w.recMeta = recMeta
	w.fieldNames = w.recMeta.MungedNames()
	w.buf = &bytes.Buffer{}
	w.enc = goccy.NewEncoder(io.Discard, newDecimalMarshaler(w.pr.DecimalAsNumber))
	w.clrs = make([]*colorz.Style, len(w.recMeta))
	w.byValue = make([]bool, len(w.recMeta))
	w.keys = make([]string, len(w.recMeta))
	w.null = w.pr.Null.Sprint("null")

	var (
		node ast.Node
		err  error
	)

	// Generate the field keys and colors
	for i := range w.recMeta {
		node, err = w.enc.EncodeToNode(w.recMeta[i].MungedName())
		if err != nil {
			// Shouldn't happen
			return errz.Wrapf(err, "yaml: failed to encode field name: %s", w.recMeta[i].MungedName())
		}
		if node == nil {
			// Also shouldn't happen
			return errz.Errorf("yaml: failed to encode field name: %s: encoded to nil", w.recMeta[i].MungedName())
		}

		w.keys[i] = w.pr.Key.Sprint(recordKeyString(node))

		// Set up the colors: the column's kind picks the style.
		if w.recMeta[i].Kind() == kind.Unknown {
			// The declared kind doesn't determine the color; resolve it from
			// the Go value type at write time, mirroring the JSON encoder. See #851.
			w.clrs[i] = w.pr.Unknown
			w.byValue[i] = true
		} else {
			w.clrs[i] = w.pr.ForKind(w.recMeta[i].Kind())
		}
	}

	return nil
}

// colorForValue returns the style to apply to val, dispatching on the Go value
// type. It mirrors the JSON encoder's value-type dispatch (see jsonw.encodeAny)
// and is used for columns whose declared kind is kind.Unknown, where the column
// style can't be determined from metadata alone. See #851. Values that
// WriteRecords renders as null never reach here, and a time.Time is rendered
// by renderTime upstream.
func colorForValue(pr *output.Printing, val any) *colorz.Style {
	return pr.ForValue(val)
}

// WriteRecords implements output.RecordWriter.
func (w *recordWriter) WriteRecords(ctx context.Context, recs []record.Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(recs) == 0 {
		return nil
	}

	var (
		err  error
		node ast.Node

		buf     = w.buf
		clrs    = w.clrs
		byValue = w.byValue
		keys    = w.keys
	)

	for i, rec := range recs {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		buf.WriteString("- ")

		for j := range rec {
			if j > 0 {
				buf.WriteString("\n" + recordIndent)
			}
			buf.WriteString(keys[j])
			buf.WriteString(": ")
			val := w.pr.TimeValue(w.recMeta[j].Kind(), rec[j])

			if val == nil {
				buf.WriteString(w.null)
				continue
			}

			if tm, ok := val.(time.Time); ok {
				var s string
				s, err = w.renderTime(w.recMeta[j], tm)
				if err != nil {
					return err
				}
				buf.WriteString(s)
				continue
			}

			// goccy renders a []byte as a YAML sequence of byte ints. Instead
			// encode it as a base64 string, matching the JSON output. A nil
			// slice is a NULL value, rendered as null like the JSON encoder
			// (a typed-nil []byte does not satisfy the val == nil check above).
			// See #851.
			if b, ok := val.([]byte); ok {
				if b == nil {
					buf.WriteString(w.null)
					continue
				}
				val = base64.StdEncoding.EncodeToString(b)
			}

			node, err = w.enc.EncodeToNode(val)
			if err != nil {
				return errz.Wrapf(err, "yaml: failed to encode result: [%d].%s",
					i, w.recMeta[j].MungedName())
			}

			if node == nil {
				// Shouldn't happen
				buf.WriteString(w.null)
			} else {
				clr := clrs[j]
				if byValue[j] {
					// Resolve the color from the original record value, which
					// may have been transformed above (e.g. []byte to base64).
					clr = colorForValue(w.pr, rec[j])
				}
				buf.WriteString(clr.Sprint(recordValueString(node, false)))
			}
		}

		buf.WriteRune('\n')
	}

	return nil
}

// Flush implements output.RecordWriter.
func (w *recordWriter) Flush(context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.buf.WriteTo(w.out)
	return errz.Err(err)
}

// Close implements output.RecordWriter.
func (w *recordWriter) Close(ctx context.Context) error {
	return w.Flush(ctx)
}

// renderTime renders the *time.Time val into a fully-rendered string
// ready for writing out.
func (w *recordWriter) renderTime(fieldMeta *record.FieldMeta, val any) (string, error) {
	style := w.pr.ForKind(fieldMeta.Kind())
	if val == nil {
		return w.null, nil
	}

	var (
		pr            = w.pr
		timeFormatter func(time.Time) string
		asNumber      bool
		isNumber      bool
		tm            time.Time
		ok            bool
	)

	if tm, ok = val.(time.Time); !ok {
		return "", errz.Errorf("unexpected value type: expected %T, but got %T", tm, val)
	}

	switch fieldMeta.Kind() { //nolint:exhaustive
	case kind.Date:
		timeFormatter = pr.FormatDate
		asNumber = pr.FormatDateAsNumber
	case kind.Time:
		timeFormatter = pr.FormatTime
		asNumber = pr.FormatTimeAsNumber
	default:
		// As well as kind.Datetime, this is for a column whose declared type doesn't
		// give its kind. Its first value does, and a later one can be a time. The
		// other record writers do the same.
		timeFormatter = pr.FormatDatetime
		asNumber = pr.FormatDatetimeAsNumber
	}

	v := timeFormatter(tm)
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		isNumber = true
	}

	if (isNumber && asNumber) || isGoccyTimestamp(v) {
		return style.Sprint(v), nil
	}

	// For safety, we'll use the goccy encoder to render the value.
	node, err := w.enc.EncodeToNode(v)
	if err != nil {
		return "", errz.Err(err)
	}

	// Quote text that YAML would read as a number. The encoder doesn't quote all of
	// it: for example, "09". If asNumber is true, a number was returned above.
	forceQuote := isNumber || hourMinuteRegex.MatchString(v)
	return style.Sprint(recordValueString(node, forceQuote)), nil
}

// isGoccyTimestamp returns true if one of the timestamp values that goccy has
// decided it wants to enquote. This goccy change occurred in v0.15.9.
//
// See:
//   - Issue: https://github.com/goccy/go-yaml/issues/430
//   - PR: https://github.com/goccy/go-yaml/pull/515
//
// However, sq does NOT want to enquote these values. This function is a
// workaround (copied from goccy) to determine if val one of these values. If
// it is, renderTime renders the value directly.
//
// We probably don't need to go to all of this trouble in renderTime, and could
// just render the value directly as a string, but if the rendered output is
// weird (e.g. includes newlines?), it's better to play it safe and use the
// goccy encoder's EncodeToNode method.

func isGoccyTimestamp(val string) bool {
	for _, format := range goccyTimestampFormats {
		if _, err := time.Parse(format, val); err == nil {
			return true
		}
	}
	return false
}

// This is a subset of the formats permitted by the regular expression
// defined at http://yaml.org/type/timestamp.html. Note that time.Parse
// cannot handle: "2001-12-14 21:59:43.10 -5" from the examples.
var goccyTimestampFormats = []string{
	time.RFC3339Nano,
	"2006-01-02t15:04:05.999999999Z07:00", // RFC3339Nano with lower-case "t".
	time.DateTime,
	time.DateOnly,
}

// hourMinuteRegex matches text such as "13:14", "+13:14" or "13:14.5", which a
// YAML 1.1 parser reads as a number in base 60. The same goes for "13:14:15",
// but the regex doesn't match that, because it's the default time format, which
// sq doesn't quote.
var hourMinuteRegex = regexp.MustCompile(`^[-+]?[0-9]+:[0-9]+(\.[0-9]*)?$`)
