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
	"unicode/utf8"

	goccy "github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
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
	// keys has the YAML of each column's key. explicitKey has whether that key is
	// an explicit key, which is a key that starts with "? ".
	keys        []string
	explicitKey []bool
	mu          sync.Mutex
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

// needsQuotes returns true if node, a value in the zero-indexed col, must have
// quotes because of its key. goccy can't read a literal block, which the writer
// uses for a multiline string, after an explicit key that has quotes.
func (w *recordWriter) needsQuotes(col int, node ast.Node) bool {
	n, ok := node.(*ast.StringNode)
	return ok && w.explicitKey[col] && strings.ContainsRune(n.Value, '\n')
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
	w.explicitKey = make([]bool, len(w.recMeta))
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

		key := recordKeyString(node)
		w.keys[i] = w.pr.Key.Sprint(key)
		if utf8.RuneCountInString(key) > maxImplicitKeyRunes {
			w.keys[i] = "? " + w.keys[i] + "\n" + recordIndent
			w.explicitKey[i] = true
		}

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
				s, err = w.renderTime(j, tm)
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

			// Write a number as is. goccy treats an integer of more than 64 bits
			// as a string, which would be quoted as text that looks like a number.
			if d, ok := val.(decimal.Decimal); ok && w.pr.DecimalAsNumber {
				clr := clrs[j]
				if byValue[j] {
					clr = colorForValue(w.pr, d)
				}
				buf.WriteString(clr.Sprint(stringz.FormatDecimal(d)))
				continue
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
				buf.WriteString(clr.Sprint(recordValueString(node, w.needsQuotes(j, node))))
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

// renderTime renders val, a time.Time in the zero-indexed col, into a
// fully-rendered string ready for writing out.
func (w *recordWriter) renderTime(col int, val any) (string, error) {
	fieldMeta := w.recMeta[col]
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
	case kind.Datetime:
		timeFormatter = pr.FormatDatetime
		asNumber = pr.FormatDatetimeAsNumber
	case kind.Date:
		timeFormatter = pr.FormatDate
		asNumber = pr.FormatDateAsNumber
	case kind.Time:
		timeFormatter = pr.FormatTime
		asNumber = pr.FormatTimeAsNumber
	default:
		// Shouldn't happen
		return "", errz.Errorf("unexpected data kind: expected a time-like value, but got {%s}: %v",
			fieldMeta.Kind(), val)
	}

	v := timeFormatter(tm)
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		isNumber = true
	}

	// Don't quote a date or time that YAML reads as a timestamp, which is what
	// it is.
	if (isNumber && asNumber) || ioz.IsYAMLTimestamp(v) {
		return style.Sprint(v), nil
	}

	// For safety, we'll use the goccy encoder to render the value.
	node, err := w.enc.EncodeToNode(v)
	if err != nil {
		return "", errz.Err(err)
	}

	// Quote text that YAML would read as a number. The encoder doesn't quote all of
	// it: for example, "09". If asNumber is true, a number was returned above.
	forceQuote := isNumber || hourMinuteRegex.MatchString(v) || w.needsQuotes(col, node)
	return style.Sprint(recordValueString(node, forceQuote)), nil
}

// hourMinuteRegex matches text such as "13:14", "+13:14" or "13:14.5", which a
// YAML 1.1 parser reads as a number in base 60. The same goes for "13:14:15",
// but the regex doesn't match that, because it's the default time format, which
// sq doesn't quote.
var hourMinuteRegex = regexp.MustCompile(`^[-+]?[0-9]+:[0-9]+(\.[0-9]*)?$`)
