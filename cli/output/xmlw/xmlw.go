// Package xmlw implements output writers for XML.
package xmlw

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// recordWriter implements output.RecordWriter.
type recordWriter struct {
	out io.Writer
	pr  *output.Printing

	// outBuf holds output prior to flushing.
	outBuf *bytes.Buffer

	elemColor *colorz.Style

	// byValue is true for columns whose style is picked per value, by the
	// value's Go type, because the column's kind is unknown.
	byValue []bool

	tplRecStart string
	tplRecEnd   string

	recMeta record.Meta

	tplFieldStart []string
	tplFieldEnd   []string

	fieldPrintFns []func(w io.Writer, a ...any)

	// recWritten indicates that at least one record has been written
	// to outBuf.
	recsWritten bool
}

const (
	decl            = "<?xml version=\"1.0\"?>"
	recsElementName = "records"
	recElemName     = "record"
)

// RecordsStart is the text, without color, that the writer puts before the
// first record. It's written with that record, and not by Open, because a
// document without records has an empty element instead.
const RecordsStart = "\n<" + recsElementName + ">"

var _ output.NewRecordWriterFunc = NewRecordWriter

// NewRecordWriter returns an output.RecordWriter instance for XML.
func NewRecordWriter(out io.Writer, pr *output.Printing) output.RecordWriter {
	pr = pr.Scoped(theme.ScopeXML)
	// Element names take the key style (xml.key). The writer used to add
	// faint itself; the default theme's xml.key now includes it.
	return &recordWriter{out: out, pr: pr, elemColor: pr.Key}
}

// Open implements output.RecordWriter.
func (w *recordWriter) Open(_ context.Context, recMeta record.Meta) error {
	w.recMeta = recMeta

	var indent, newline string
	if !w.pr.Compact {
		indent = w.pr.Indent
		newline = "\n"
	}

	w.fieldPrintFns = make([]func(w io.Writer, a ...any), len(recMeta))
	w.byValue = make([]bool, len(recMeta))

	w.tplFieldStart = make([]string, len(recMeta))
	w.tplFieldEnd = make([]string, len(recMeta))

	w.tplRecStart = "\n" + indent + w.elemColor.Sprintf("<%s>", recElemName)
	w.tplRecEnd = newline + indent + w.elemColor.Sprintf("</%s>", recElemName)

	for i, name := range recMeta.MungedNames() {
		elementName := xmlElementName(name)
		w.tplFieldStart[i] = newline + indent + indent + w.elemColor.Sprintf("<%s>", elementName)
		w.tplFieldEnd[i] = w.elemColor.Sprintf("</%s>", elementName)

		if w.pr.IsMonochrome() {
			w.fieldPrintFns[i] = monoPrint
			continue
		}

		if w.recMeta[i].Kind() == kind.Null {
			// Null elements are omitted.
			w.fieldPrintFns[i] = monoPrint
			continue
		}
		w.fieldPrintFns[i] = w.pr.ForKind(w.recMeta[i].Kind()).FprintFunc()
		// For a column of unknown kind, the value's Go type picks the
		// style, as in the other writers. See writeRecord.
		w.byValue[i] = w.recMeta[i].Kind() == kind.Unknown
	}

	w.outBuf = &bytes.Buffer{}
	w.outBuf.WriteString(w.pr.PuncDeclaration.Sprint(decl))
	return nil
}

// xmlElementName returns name as an XML element name. Characters other
// than letters and numbers become '_', as do the letters and numbers that
// XML doesn't allow in a name, such as '²' and 'µ'. An XML name can't be
// empty or start with a digit, so for a column name such as "1", "2024" or ""
// (all of which a SQL query can produce), a '_' is prepended.
func xmlElementName(name string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.Is(xmlNameChars, r) {
			return r
		}
		return '_'
	}, stringz.SanitizeAlphaNumeric(name, '_'))

	// XML 1.0 has allowed a name to start with a digit other than 0-9 since
	// its fifth edition, but many parsers still reject that.
	if r, _ := utf8.DecodeRuneInString(s); s == "" || unicode.IsDigit(r) {
		s = "_" + s
	}
	return s
}

// xmlNameChars holds the characters that can appear in an XML name: NameChar
// in the XML 1.0 spec, fifth edition.
//
// See: https://www.w3.org/TR/xml/#NT-NameChar
var xmlNameChars = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: '-', Hi: '.', Stride: 1},
		{Lo: '0', Hi: ':', Stride: 1},
		{Lo: 'A', Hi: 'Z', Stride: 1},
		{Lo: '_', Hi: '_', Stride: 1},
		{Lo: 'a', Hi: 'z', Stride: 1},
		{Lo: 0xB7, Hi: 0xB7, Stride: 1},
		{Lo: 0xC0, Hi: 0xD6, Stride: 1},
		{Lo: 0xD8, Hi: 0xF6, Stride: 1},
		{Lo: 0xF8, Hi: 0x37D, Stride: 1},
		{Lo: 0x37F, Hi: 0x1FFF, Stride: 1},
		{Lo: 0x200C, Hi: 0x200D, Stride: 1},
		{Lo: 0x203F, Hi: 0x2040, Stride: 1},
		{Lo: 0x2070, Hi: 0x218F, Stride: 1},
		{Lo: 0x2C00, Hi: 0x2FEF, Stride: 1},
		{Lo: 0x3001, Hi: 0xD7FF, Stride: 1},
		{Lo: 0xF900, Hi: 0xFDCF, Stride: 1},
		{Lo: 0xFDF0, Hi: 0xFFFD, Stride: 1},
	},
	R32:         []unicode.Range32{{Lo: 0x10000, Hi: 0xEFFFF, Stride: 1}},
	LatinOffset: 8,
}

// monoPrint delegates to fmt.Fprint, for
// monochrome (non-color) printing.
func monoPrint(w io.Writer, a ...any) {
	_, _ = fmt.Fprint(w, a...)
}

// Flush implements output.RecordWriter.
func (w *recordWriter) Flush(context.Context) error {
	_, err := w.outBuf.WriteTo(w.out) // resets buf
	return errz.Err(err)
}

// Close implements output.RecordWriter.
func (w *recordWriter) Close(ctx context.Context) error {
	w.outBuf.WriteByte('\n')

	if w.recsWritten {
		w.outBuf.WriteString(w.elemColor.Sprintf("</%s>", recsElementName))
	} else {
		// empty element: <records />
		w.outBuf.WriteString(w.elemColor.Sprintf("<%s />", recsElementName))
	}

	w.outBuf.WriteByte('\n')

	return w.Flush(ctx)
}

// WriteRecords implements output.RecordWriter.
// Note that (by design) the XML element is omitted for any nil value
// in a record.
func (w *recordWriter) WriteRecords(ctx context.Context, recs []record.Record) error {
	if len(recs) == 0 {
		return nil
	}

	if !w.recsWritten {
		w.outBuf.WriteByte('\n')
		w.outBuf.WriteString(w.elemColor.Sprintf("<%s>", recsElementName))
		w.recsWritten = true
	}

	var err error
	for _, rec := range recs {
		err = w.writeRecord(ctx, rec)
		if err != nil {
			return err
		}
	}

	return nil
}

func (w *recordWriter) writeRecord(ctx context.Context, rec record.Record) error {
	var err error
	tmpBuf := &bytes.Buffer{}

	w.outBuf.WriteString(w.tplRecStart)

	for i, val := range rec {
		if val == nil {
			continue // omit the element if val is nil
		}

		w.outBuf.WriteString(w.tplFieldStart[i])

		printFn := w.fieldPrintFns[i]
		if w.byValue[i] {
			printFn = w.pr.ForValue(val).FprintFunc()
		}

		switch val := w.pr.TimeValue(w.recMeta[i].Kind(), val).(type) {
		default:
			// should never happen
			err = xml.EscapeText(tmpBuf, fmt.Appendf(nil, "%v", val))
			if err != nil {
				return errz.Err(err)
			}
			printFn(w.outBuf, tmpBuf.String())
			tmpBuf.Reset()
		case string:
			err = xml.EscapeText(tmpBuf, []byte(val))
			if err != nil {
				return errz.Err(err)
			}
			printFn(w.outBuf, tmpBuf.String())
			tmpBuf.Reset()
		case []byte:
			printFn(w.outBuf, base64.StdEncoding.EncodeToString(val))
		case bool:
			printFn(w.outBuf, strconv.FormatBool(val))
		case int64:
			printFn(w.outBuf, strconv.FormatInt(val, 10))
		case float64:
			printFn(w.outBuf, stringz.FormatFloat(val))
		case decimal.Decimal:
			printFn(w.outBuf, stringz.FormatDecimal(val))
		case time.Time:
			var formatted string
			switch w.recMeta[i].Kind() { //nolint:exhaustive
			default:
				formatted = w.pr.FormatDatetime(val)
			case kind.Time:
				formatted = w.pr.FormatTime(val)
			case kind.Date:
				formatted = w.pr.FormatDate(val)
			}
			err = xml.EscapeText(tmpBuf, []byte(formatted))
			if err != nil {
				return errz.Err(err)
			}
			printFn(w.outBuf, tmpBuf.String())
			tmpBuf.Reset()
		}

		w.outBuf.WriteString(w.tplFieldEnd[i])
	}

	w.outBuf.WriteString(w.tplRecEnd)

	if w.outBuf.Len() > w.pr.FlushThreshold {
		return w.Flush(ctx)
	}

	return nil
}
