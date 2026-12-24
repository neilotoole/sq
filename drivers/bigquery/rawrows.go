package bigquery

import (
	"context"
	"encoding/base64"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/civil"
	gax "github.com/googleapis/gax-go/v2"
	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/iterator"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Google's client v1.87.0 gets some values wrong. It drops the minus sign of
// an INTERVAL whose years or hours are zero, and fails on some RANGE values.
// This file reads a job's rows from the REST API and converts them itself.

// needsRawRead returns true if the client can't be trusted to convert the
// rows of a result with schema.
func needsRawRead(schema bigquery.Schema) bool {
	return hasBadType(schema, false)
}

// hasBadType is needsRawRead for a result, or, if nested is true, for the
// fields of a STRUCT.
func hasBadType(schema bigquery.Schema, nested bool) bool {
	for _, f := range schema {
		switch f.Type { //nolint:exhaustive
		case bigquery.IntervalFieldType:
			return true
		case bigquery.RecordFieldType:
			if hasBadType(f.Schema, true) {
				return true
			}
		case bigquery.RangeFieldType:
			// The client can't read a RANGE in a STRUCT, nor the text form of a
			// timestamp in a RANGE.
			if nested || (f.RangeElementType != nil && f.RangeElementType.Type == bigquery.TimestampFieldType) {
				return true
			}
		}
	}
	return false
}

// rawReader reads the rows of a finished query job, from the start. It runs no
// query, and bills nothing.
type rawReader struct {
	ctx       context.Context
	rest      *bq.Service
	job       *bigquery.Job
	pageToken string // Of the next page. Empty after the last page.
	schema    bigquery.Schema
	page      []*bq.TableRow // The rows not yet returned.
	waits     waits
}

// newRawReader returns a reader that has read the first page of job's rows.
func newRawReader(ctx context.Context, c *connector, job *bigquery.Job) (*rawReader, error) {
	r := &rawReader{ctx: ctx, rest: c.rest, waits: c.waits, job: job}
	schema, err := r.fetch()
	if err != nil {
		return nil, err
	}
	r.schema = schemaFromREST(schema.Fields)
	return r, nil
}

// next returns the next row, or iterator.Done.
func (r *rawReader) next() ([]bigquery.Value, error) {
	for len(r.page) == 0 {
		if r.pageToken == "" {
			return nil, iterator.Done
		}
		if _, err := r.fetch(); err != nil {
			return nil, err
		}
	}
	cells := r.page[0].F
	r.page = r.page[1:]

	if len(cells) != len(r.schema) {
		return nil, errz.Errorf("bigquery: row has %d values for %d columns", len(cells), len(r.schema))
	}
	row := make([]bigquery.Value, len(cells))
	for i, f := range r.schema {
		var err error
		if row[i], err = rawValue(f, cells[i].V); err != nil {
			return nil, errz.Wrapf(err, "bigquery: column {%s}", decodeName(f.Name))
		}
	}
	return row, nil
}

// fetch reads the next page, and returns its schema.
func (r *rawReader) fetch() (*bq.TableSchema, error) {
	call := r.rest.Jobs.GetQueryResults(r.job.ProjectID(), r.job.ID()).
		FormatOptionsUseInt64Timestamp(true).
		Fields("jobComplete", "schema", "rows", "pageToken")
	if loc := r.job.Location(); loc != "" {
		call.Location(loc)
	}
	if r.pageToken != "" {
		call.PageToken(r.pageToken)
	}

	var resp *bq.GetQueryResultsResponse
	start := time.Now()
	backoff := gax.Backoff{Initial: r.waits.pause, Max: r.waits.maxPause, Multiplier: 2}
	err := gax.Invoke(r.ctx, func(ctx context.Context, _ gax.CallSettings) (err error) {
		resp, err = call.Context(ctx).Do()
		return err
	}, gax.WithRetry(func() gax.Retryer {
		// The query has been billed by now, so a passing failure shouldn't lose
		// its result.
		return gax.OnErrorFunc(backoff, func(err error) bool {
			return isRetryable(err) && time.Since(start) < r.waits.retry
		})
	}))
	if err != nil {
		return nil, errz.Err(err)
	}
	if !resp.JobComplete || resp.Schema == nil {
		return nil, errz.New("bigquery: the query's result isn't available")
	}
	r.page, r.pageToken = resp.Rows, resp.PageToken
	return resp.Schema, nil
}

// schemaFromREST converts the parts of a result's schema that the driver uses.
// Google's client doesn't export its own conversion.
func schemaFromREST(fields []*bq.TableFieldSchema) bigquery.Schema {
	schema := make(bigquery.Schema, len(fields))
	for i, f := range fields {
		schema[i] = &bigquery.FieldSchema{
			Name:      f.Name,
			Type:      bigquery.FieldType(f.Type),
			Repeated:  f.Mode == "REPEATED",
			Required:  f.Mode == "REQUIRED",
			MaxLength: f.MaxLength,
			Precision: f.Precision,
			Scale:     f.Scale,
		}
		if len(f.Fields) > 0 {
			schema[i].Schema = schemaFromREST(f.Fields)
		}
		if f.RangeElementType != nil {
			schema[i].RangeElementType = &bigquery.RangeElementType{Type: bigquery.FieldType(f.RangeElementType.Type)}
		}
	}
	return schema
}

// rawValue converts v, a value of field f as decoded from the REST API's JSON,
// to the type that Google's client uses for f. An interval keeps its signs.
func rawValue(f *bigquery.FieldSchema, v any) (bigquery.Value, error) {
	if v == nil {
		return nil, nil //nolint:nilnil
	}

	if f.Repeated {
		elem := *f
		elem.Repeated = false
		return rawCells(v, func(int) *bigquery.FieldSchema { return &elem })
	}

	if f.Type == bigquery.RecordFieldType {
		record, ok := v.(map[string]any)
		if !ok {
			return nil, errz.Errorf("unexpected JSON type %T for %s", v, typeName(f))
		}
		if cells, ok := record["f"].([]any); !ok || len(cells) != len(f.Schema) {
			return nil, errz.Errorf("the value doesn't have the fields of %s", typeName(f))
		}
		return rawCells(record["f"], func(i int) *bigquery.FieldSchema { return f.Schema[i] })
	}

	s, ok := v.(string)
	if !ok {
		return nil, errz.Errorf("unexpected JSON type %T for %s", v, typeName(f))
	}
	return rawScalar(f, s)
}

// rawCells converts v, which must be an array of JSON objects of the form
// {"v": value}. The type of value i is that of fieldAt(i).
func rawCells(v any, fieldAt func(i int) *bigquery.FieldSchema) (bigquery.Value, error) {
	cells, ok := v.([]any)
	if !ok {
		return nil, errz.Errorf("unexpected JSON type %T for an array", v)
	}
	vals := make([]bigquery.Value, len(cells))
	for i := range cells {
		cell, ok := cells[i].(map[string]any)
		if !ok {
			return nil, errz.Errorf("unexpected JSON type %T for an array element", cells[i])
		}
		var err error
		if vals[i], err = rawValue(fieldAt(i), cell["v"]); err != nil {
			return nil, err
		}
	}
	return vals, nil
}

// rawScalar converts s, the text of a value of f's type.
func rawScalar(f *bigquery.FieldSchema, s string) (v bigquery.Value, err error) {
	switch f.Type { //nolint:exhaustive
	case bigquery.BytesFieldType:
		v, err = base64.StdEncoding.DecodeString(s)
	case bigquery.IntegerFieldType:
		v, err = strconv.ParseInt(s, 10, 64)
	case bigquery.FloatFieldType:
		v, err = strconv.ParseFloat(s, 64)
	case bigquery.BooleanFieldType:
		v, err = strconv.ParseBool(s)
	case bigquery.NumericFieldType, bigquery.BigNumericFieldType:
		r, ok := new(big.Rat).SetString(s)
		if !ok {
			return nil, errz.Errorf("invalid %s value {%s}", f.Type, s)
		}
		v = r
	case bigquery.DateFieldType:
		v, err = civil.ParseDate(s)
	case bigquery.TimeFieldType:
		v, err = civil.ParseTime(s)
	case bigquery.DateTimeFieldType:
		v, err = civil.ParseDateTime(s)
	case bigquery.TimestampFieldType:
		return rawTimestamp(s)
	case bigquery.IntervalFieldType:
		return rawInterval(s)
	case bigquery.RangeFieldType:
		return rawRange(f, s)
	default:
		// STRING, GEOGRAPHY and JSON, and any type that sq doesn't know.
		v = s
	}
	if err != nil {
		return nil, errz.Err(err)
	}
	return v, nil
}

// rawTimestamp parses a timestamp, exactly. An integer is microseconds since
// the epoch, which is what rawReader asks for. A number with a fraction or an
// exponent is seconds, as in a RANGE, which that request doesn't affect.
func rawTimestamp(s string) (bigquery.Value, error) {
	if micros, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.UnixMicro(micros).UTC(), nil
	}
	r, ok := new(big.Rat).SetString(s)
	if ok {
		r.Mul(r, big.NewRat(1_000_000, 1))
	}
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		return nil, errz.Errorf("invalid TIMESTAMP value {%s}", s)
	}
	return time.UnixMicro(r.Num().Int64()).UTC(), nil
}

// intervalRe matches an INTERVAL, "[sign]Y-M [sign]D [sign]H:M:S[.F]".
var intervalRe = regexp.MustCompile(`^(-?)(\d+)-(\d+) (-?\d+) (-?)(\d+):(\d+):(\d+)(?:\.(\d{1,9}))?$`)

// rawInterval parses an interval. The first sign applies to the years and
// months, and the last to the hours, minutes, seconds and fraction, even if
// the years or hours are zero.
func rawInterval(s string) (bigquery.Value, error) {
	m := intervalRe.FindStringSubmatch(s)
	if m == nil {
		return nil, errz.Errorf("invalid INTERVAL value {%s}", s)
	}
	yearSign, timeSign := m[1], m[5]
	nanos := m[9] + strings.Repeat("0", 9-len(m[9]))

	iv := &bigquery.IntervalValue{}
	for _, part := range []struct {
		dest *int32
		text string
	}{
		{&iv.Years, yearSign + m[2]},
		{&iv.Months, yearSign + m[3]},
		{&iv.Days, m[4]},
		{&iv.Hours, timeSign + m[6]},
		{&iv.Minutes, timeSign + m[7]},
		{&iv.Seconds, timeSign + m[8]},
		{&iv.SubSecondNanos, timeSign + nanos},
	} {
		n, err := strconv.ParseInt(part.text, 10, 32)
		if err != nil {
			return nil, errz.Wrapf(err, "invalid INTERVAL value {%s}", s)
		}
		*part.dest = int32(n)
	}
	return iv, nil
}

// rawRange parses a RANGE, such as "[2024-01-01, UNBOUNDED)".
func rawRange(f *bigquery.FieldSchema, s string) (bigquery.Value, error) {
	start, end, ok := strings.Cut(s, ", ")
	if !ok || !strings.HasPrefix(start, "[") || !strings.HasSuffix(end, ")") {
		return nil, errz.Errorf("invalid RANGE value {%s}", s)
	}
	if f.RangeElementType == nil {
		return nil, errz.New("the RANGE has no element type")
	}

	rv := &bigquery.RangeValue{}
	elem := &bigquery.FieldSchema{Type: f.RangeElementType.Type}
	for _, part := range []struct {
		dest *bigquery.Value
		text string
	}{
		{&rv.Start, start[1:]},
		{&rv.End, end[:len(end)-1]},
	} {
		if part.text == "UNBOUNDED" {
			continue
		}
		v, err := rawScalar(elem, part.text)
		if err != nil {
			return nil, errz.Wrapf(err, "invalid RANGE value {%s}", s)
		}
		*part.dest = v
	}
	return rv, nil
}
