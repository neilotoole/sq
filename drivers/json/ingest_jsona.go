package json

import (
	"bytes"
	"context"
	stdj "encoding/json"
	"errors"
	"io"
	"math"
	"time"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// DetectJSONA returns a files.TypeDetectFunc for TypeJSONA.
// Each line of input must be a valid JSON array.
func DetectJSONA(sampleSize int) files.TypeDetectFunc {
	return func(ctx context.Context, newRdrFn files.NewReaderFunc) (detected drivertype.Type,
		score float32, err error,
	) {
		log := lg.FromContext(ctx)
		start := time.Now()
		defer func() {
			log.Debug("JSONA detection complete", lga.Elapsed, time.Since(start), lga.Score, score)
		}()

		var r1, r2 io.ReadCloser

		r1, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Err(err)
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r1)
		if cannotBeJSON(r1) {
			return drivertype.None, 0, nil
		}

		r2, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Err(err)
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r2)

		sc := scannerz.NewScanner(ctx, r2)

		var validLines int
		var line []byte

		for sc.Scan() {
			select {
			case <-ctx.Done():
				return drivertype.None, 0, ctx.Err()
			default:
			}

			if err = sc.Err(); err != nil {
				return drivertype.None, 0, errz.Wrap(err, "jsona")
			}

			line = sc.Bytes()
			if len(line) == 0 {
				// Probably want to skip blank lines? Maybe
				continue
			}

			// Each line of JSONA must open with left bracket
			if line[0] != '[' {
				return drivertype.None, 0, nil
			}

			// If the line is JSONA, it should marshall into []any
			var fields []any
			err = stdj.Unmarshal(line, &fields)
			if err != nil {
				return drivertype.None, 0, nil
			}

			// JSONA must consist only of values, not objects. Any object
			// would get marshalled into a map[string]any, so
			// we check for that.
			for _, field := range fields {
				if _, ok := field.(map[string]any); ok {
					return drivertype.None, 0, nil
				}
			}

			validLines++
			if validLines >= sampleSize {
				break
			}
		}

		if err = sc.Err(); err != nil {
			return drivertype.None, 0, errz.Wrap(err, "jsona")
		}

		if validLines > 0 {
			return drivertype.JSONA, 1.0, nil
		}

		return drivertype.None, 0, nil
	}
}

func ingestJSONA(ctx context.Context, job *ingestJob) error {
	log := lg.FromContext(ctx)

	predictR, err := job.newRdrFn(ctx)
	if err != nil {
		return errz.Err(err)
	}

	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, predictR)

	colKinds, readMungeFns, err := detectColKindsJSONA(ctx, predictR, job.sampleSize)
	if err != nil {
		return err
	}

	if len(colKinds) == 0 || len(readMungeFns) == 0 {
		return errz.Errorf("import %s: number of fields is zero", drivertype.JSONA)
	}

	colNames := make([]string, len(colKinds))
	for i := range colNames {
		colNames[i] = stringz.GenerateAlphaColName(i, true)
	}

	// And now we need to create the dest table in destGrip
	tblDef := schema.NewTable(source.MonotableName, colNames, colKinds)
	db, err := job.destGrip.DB(ctx)
	if err != nil {
		return err
	}

	err = job.destGrip.SQLDriver().CreateTable(ctx, db, tblDef)
	if err != nil {
		return errz.Wrapf(err, "import %s: failed to create dest scratch table", drivertype.JSONA)
	}

	recMeta, err := getRecMeta(ctx, job.destGrip, tblDef)
	if err != nil {
		return err
	}

	r, err := job.newRdrFn(ctx)
	if err != nil {
		return errz.Err(err)
	}
	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r)

	insertWriter := libsq.NewDBWriter(
		libsq.MsgIngestRecords,
		job.destGrip,
		tblDef.Name,
		tuning.OptRecBufSize.Get(job.destGrip.Source().Options),
	)

	inserted, err := execInsertJSONA(ctx, insertWriter, recMeta, r, colNames, readMungeFns)
	if err != nil {
		return err
	}

	log.Debug(
		"Inserted rows",
		lga.Count, inserted,
		lga.Target, source.Target(job.destGrip.Source(), tblDef.Name),
	)
	return nil
}

// execInsertJSONA writes the JSONA records from r via recw, waits for recw to
// complete, and returns the number of records written.
//
// On failure, execInsertJSONA cancels recw before it closes the record
// channel, so that recw rolls back rather than commits the records sent so
// far. And it waits for recw before it returns, whether or not it failed: the
// caller may close the DB and delete its file next, which must not happen
// while recw's tx is still open (gh1463).
func execInsertJSONA(ctx context.Context, recw libsq.RecordWriter, recMeta record.Meta, r io.Reader,
	colNames []string, mungeFns []kind.MungeFunc,
) (written int64, err error) {
	ctx, cancelFn := context.WithCancel(ctx)
	// We don't do "defer cancelFn" here. The cancelFn is passed
	// to recw, whose Wait method invokes it.

	recordCh, errCh, err := recw.Open(ctx, cancelFn, recMeta)
	if err != nil {
		cancelFn()
		return 0, err
	}

	if err = sendJSONARecords(ctx, recordCh, errCh, r, colNames, mungeFns); err != nil {
		// Cancel before closing recordCh: a closed recordCh with ctx not
		// canceled tells recw to commit.
		cancelFn()
		close(recordCh)
		_, _ = recw.Wait()
		return 0, err
	}

	close(recordCh)
	return recw.Wait()
}

// sendJSONARecords reads JSON records from r and sends them on recordCh. It
// doesn't close recordCh. A munge failure is reported with the column name
// (from colNames) and the 1-based number of the record, not counting blank
// lines.
func sendJSONARecords(ctx context.Context, recordCh chan<- record.Record, errCh <-chan error, r io.Reader,
	colNames []string, mungeFns []kind.MungeFunc,
) error {
	sc := scannerz.NewScanner(ctx, r)
	var line []byte
	var err error
	var rowNum int

	for sc.Scan() {
		if err = sc.Err(); err != nil {
			return errz.Err(err)
		}

		line = sc.Bytes()
		if len(line) == 0 {
			// Probably want to skip blank lines? Maybe
			continue
		}

		rowNum++

		// Each line of JSONA must open with left bracket
		if line[0] != '[' {
			return errz.New("malformed JSONA input")
		}

		// If the line is JSONA, it should marshal into []any
		var rec []any
		err = unmarshalNumbers(line, &rec)
		if err != nil {
			return errz.Err(err)
		}

		for i := 0; i < len(rec); i++ {
			fn := mungeFns[i]
			if fn != nil {
				var v any
				v, err = fn(rec[i])
				if err != nil {
					colName := stringz.GenerateAlphaColName(i, true)
					if i < len(colNames) {
						colName = colNames[i]
					}
					return errz.Wrapf(err, "column %q, row %d", colName, rowNum)
				}
				rec[i] = v
			}
		}

		select {
		case err = <-errCh:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case recordCh <- rec:
		}
	}

	if err = sc.Err(); err != nil {
		return errz.Err(err)
	}

	return nil
}

// detectColKindsJSONA reads JSONA lines from r, and returns
// the kind of each field. The []readMungeFunc may contain a munge
// func that should be applied to each value (or the element may be nil).
func detectColKindsJSONA(ctx context.Context, r io.Reader, sampleSize int) ([]kind.Kind, []kind.MungeFunc, error) {
	var (
		err            error
		totalLineCount int
		// jLineCount is the number of JSONA lines (totalLineCount minus empty lines)
		jLineCount int
		line       []byte
		kinds      []kind.Kind
		detectors  []*kind.Detector
		mungeFns   []kind.MungeFunc
	)

	sc := scannerz.NewScanner(ctx, r)
	for sc.Scan() {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		default:
		}

		if jLineCount > sampleSize {
			break
		}

		if err = sc.Err(); err != nil {
			return nil, nil, errz.Wrap(err, "jsona")
		}

		line = sc.Bytes()
		totalLineCount++
		if len(line) == 0 {
			// Probably want to skip blank lines? Maybe
			continue
		}

		jLineCount++

		// Each line of JSONA must open with left bracket
		if line[0] != '[' {
			return nil, nil, errz.New("jsona: line does not begin with left bracket '['")
		}

		// If the line is JSONA, it should marshall into []any
		var vals []any
		err = unmarshalNumbers(line, &vals)
		if err != nil {
			return nil, nil, errz.Err(err)
		}

		if len(vals) == 0 {
			return nil, nil, errz.Errorf("jsona: zero field count at line %d", totalLineCount)
		}

		if kinds == nil {
			kinds = make([]kind.Kind, len(vals))
			mungeFns = make([]kind.MungeFunc, len(vals))
			detectors = make([]*kind.Detector, len(vals))
			for i := range detectors {
				detectors[i] = kind.NewDetector()
			}
		}

		if len(vals) != len(kinds) {
			return nil, nil, errz.Errorf("jsona: inconsistent field count: expected %d but got %d at line %d",
				len(kinds), len(vals), totalLineCount)
		}

		for i, val := range vals {
			val = maybeFloatToInt(val)
			detectors[i].Sample(val)
		}
	}

	if jLineCount == 0 {
		return nil, nil, errz.New("jsona: empty JSONA input")
	}

	for i := range kinds {
		kinds[i], mungeFns[i], err = detectors[i].Detect()
		if err != nil {
			return nil, nil, err
		}
		if kinds[i] == kind.Null {
			kinds[i] = kind.Text
		}
	}

	return kinds, mungeFns, nil
}

// maybeFloatToInt returns an int64 if val is a float64 with a
// round integer value. If val is not a float64, it is returned
// unchanged.
//
// The JSON decoder decodes numbers into float64.
// We don't want that if the number is really an integer
// (especially important for id columns).
// So, if the float64 has zero after the decimal point '.' (that
// is to say, it's a round float like 1.0), we return the int64 value.
// A round float that doesn't fit in an int64 (for example 1e19) is
// returned as a float64: converting it would overflow.
func maybeFloatToInt(val any) any {
	if f64, ok := val.(float64); ok {
		floor := math.Floor(f64)
		if f64-floor == 0 && f64 > -(1<<63) && f64 < 1<<63 {
			return int64(floor)
		}
	}

	return val
}

// unmarshalNumbers is like json.Unmarshal, but numbers are decoded without
// first being rounded to a float64. See normalizeNumbers.
func unmarshalNumbers(data []byte, v *[]any) error {
	dec := stdj.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}

	// Like json.Unmarshal, reject anything after the first JSON value.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errz.New("invalid character after top-level value")
	}

	for i, val := range *v {
		normalized, err := normalizeNumbers(val)
		if err != nil {
			return err
		}
		(*v)[i] = normalized
	}

	return nil
}

// normalizeNumbers walks val, which was decoded by a json.Decoder that has
// UseNumber set, and replaces each json.Number with an int64 if the number is
// an integer that fits in an int64, or else with a float64. Integers beyond
// 2^53 are thus preserved exactly, instead of being rounded by a float64
// decode. A number that is out of range for a float64, such as 1e400, is an
// error, as it was when decoding directly into a float64. Other values are
// returned unchanged.
func normalizeNumbers(val any) (any, error) {
	switch val := val.(type) {
	case stdj.Number:
		if i64, err := val.Int64(); err == nil {
			return i64, nil
		}
		f64, err := val.Float64()
		if err != nil {
			return nil, errz.Err(err)
		}
		return f64, nil
	case map[string]any:
		for k, v := range val {
			normalized, err := normalizeNumbers(v)
			if err != nil {
				return nil, err
			}
			val[k] = normalized
		}
		return val, nil
	case []any:
		for i, v := range val {
			normalized, err := normalizeNumbers(v)
			if err != nil {
				return nil, err
			}
			val[i] = normalized
		}
		return val, nil
	default:
		return val, nil
	}
}
