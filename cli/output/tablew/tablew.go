// Package tablew implements text table output writers.
//
// The actual rendering of the text table is handled by a heavily modified
// version ofolekukonko/tablewriter which can be found in the internal
// sub-package. At the time, tablewriter didn't provide all the
// functionality that sq required. However, that package has been
// significantly developed since then fork, and it may be possible
// that we could dispense with the forked version entirely and directly
// use a newer version of tablewriter.
//
// This entire package could use a rewrite, a lot has changed with sq
// since this package was first created. So, if you see code in here
// that doesn't make sense to you, you're probably judging it correctly.
package tablew

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew/internal"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// table encapsulates our table implementation.
type table struct {
	out io.Writer
	pr  *output.Printing

	tblImpl *internal.Table
	header  bool
}

// RenderCell formats a single query result for callers that lay out the
// cells themselves. The caller chooses the printing scope.
func RenderCell(pr *output.Printing, knd kind.Kind, val any) string {
	return (&table{pr: pr}).renderResultCell(knd, val)
}

// renderResultCell renders a record value to a styled string. See cellText.
func (t *table) renderResultCell(knd kind.Kind, val any) string {
	style, text := t.cellText(knd, val)
	return style.Sprint(text)
}

// cellText returns the text of a record value, and the style to print it in.
// Arg val is guaranteed to be one of the types
// constrained by record.Valid.
//
// An actual null is always styled as null. Otherwise the column's kind picks
// the style; for a column of unknown kind, the value's Go type does.
func (t *table) cellText(knd kind.Kind, val any) (style *colorz.Style, text string) {
	if val == nil {
		return t.pr.Null, "NULL"
	}

	style = t.pr.ForValue(val)
	if knd != kind.Unknown && knd != kind.Null {
		style = t.pr.ForKind(knd)
	}

	switch val := t.pr.TimeValue(knd, val).(type) {
	case string:
		// Although val is string, we allow for the case where
		// the kind is not kind.Text: for example, sqlite returns
		// values of kind.Time as a string. See Printing.TimeValue.
		switch knd { //nolint:exhaustive
		case kind.Decimal:
			if d, err := decimal.NewFromString(val); err == nil {
				return style, stringz.FormatDecimal(d)
			}
			return style, val
		case kind.Bytes:
			return t.pr.Bytes, bytesText(len(val))
		default:
			return style, val
		}
	case float64:
		return style, stringz.FormatFloat(val)
	case int64:
		return style, strconv.FormatInt(val, 10)
	case uint64:
		return style, strconv.FormatUint(val, 10)
	case bool:
		return style, strconv.FormatBool(val)
	case time.Time:
		switch knd { //nolint:exhaustive
		default:
			return style, t.pr.FormatDatetime(val)
		case kind.Time:
			return style, t.pr.FormatTime(val)
		case kind.Date:
			return style, t.pr.FormatDate(val)
		}
	case []byte:
		return t.pr.Bytes, bytesText(len(val))
	case decimal.Decimal:
		return style, stringz.FormatDecimal(val)
	}

	// TODO: this should really return an error, or at least log it?
	return t.pr.Error, fmt.Sprintf("%v", val)
}

// bytesText returns the text shown for a binary value of n bytes.
func bytesText(n int) string {
	return fmt.Sprintf("[%d bytes]", n)
}

// reset resets the table internals.
func (t *table) reset() {
	t.tblImpl = internal.NewTable(t.out)
	t.setTableWriterOptions()
	t.tblImpl.SetAutoFormatHeaders(false)
	t.tblImpl.SetAutoWrapText(false)
}

func (t *table) setTableWriterOptions() {
	t.tblImpl.StripANSI = t.pr.StripANSI
	t.tblImpl.SetAlignment(internal.AlignLeft)
	t.tblImpl.SetAutoWrapText(false)
	t.tblImpl.SetBorder(false)
	t.tblImpl.SetHeaderAlignment(internal.AlignLeft)
	t.tblImpl.SetCenterSeparator("")
	t.tblImpl.SetColumnSeparator("")
	t.tblImpl.SetRowSeparator("")
	t.tblImpl.SetBorders(internal.Border{Left: false, Top: false, Right: false, Bottom: false})
	t.tblImpl.SetAutoFormatHeaders(false)
	t.tblImpl.SetHeaderDisable(!t.header)
	t.tblImpl.SetHeaderTrans(t.pr.Header.SprintFunc())
}

func (t *table) appendRowsAndRenderAll(ctx context.Context, rows [][]string) error {
	for _, v := range rows {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		t.tblImpl.Append(v)
	}
	return t.tblImpl.RenderAll(ctx)
}

func (t *table) appendRows(ctx context.Context, rows [][]string) error {
	for _, v := range rows {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		t.tblImpl.Append(v)
	}
	return nil
}

func (t *table) writeAll(ctx context.Context) error {
	return t.tblImpl.RenderAll(ctx)
}

func (t *table) writeRow(ctx context.Context, row []string) error {
	t.tblImpl.Append(row)
	return t.tblImpl.RenderAll(ctx) // Send output
}

func getColorForVal(pr *output.Printing, v any) *colorz.Style {
	return pr.ForValue(v)
}
