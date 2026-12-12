package json

import (
	"context"
	stdj "encoding/json"
	"io"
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
	"github.com/neilotoole/sq/libsq/driver"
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

	colKinds, readMungeFns, detectors, err := detectColKindsJSONA(ctx, predictR, job.sampleSize)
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

	widener := kind.NewWidener(colKinds, detectors)
	inserted, err := insertJSONA(ctx, job, tblDef, readMungeFns, widener)
	if err != nil {
		return err
	}

	err = driver.WidenIngestColKinds(ctx, job.destGrip.SQLDriver(), db, tblDef.Name, colNames, widener)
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

// insertJSONA inserts each JSONA line of the job's input into the table of
// tblDef, and returns the count of rows inserted. Each record is checked by
// widener.
func insertJSONA(ctx context.Context, job *ingestJob, tblDef *schema.Table, mungeFns []kind.MungeFunc,
	widener *kind.Widener,
) (int64, error) {
	log := lg.FromContext(ctx)

	recMeta, err := getRecMeta(ctx, job.destGrip, tblDef)
	if err != nil {
		return 0, err
	}

	r, err := job.newRdrFn(ctx)
	if err != nil {
		return 0, errz.Err(err)
	}
	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r)

	insertWriter := libsq.NewDBWriter(
		libsq.MsgIngestRecords,
		job.destGrip,
		tblDef.Name,
		tuning.OptRecBufSize.Get(job.destGrip.Source().Options),
	)

	return execInsertJSONA(ctx, insertWriter, recMeta, r, tblDef.ColNames(), mungeFns, widener)
}

// execInsertJSONA writes the JSONA records from r via recw, waits for recw to
// complete, and returns the number of records written. Each record is checked
// by widener.
//
// On failure, execInsertJSONA cancels recw before it closes the record
// channel, so that recw rolls back rather than commits the records sent so
// far. And it waits for recw before it returns, whether or not it failed: the
// caller may close the DB and delete its file next, which must not happen
// while recw's tx is still open (gh1463).
//
// The insert writer cancels the context it is opened with when it finishes,
// so that context is derived here, and the caller's work after the insert,
// such as widening column kinds, uses the caller's ctx.
func execInsertJSONA(ctx context.Context, recw libsq.RecordWriter, recMeta record.Meta, r io.Reader,
	colNames []string, mungeFns []kind.MungeFunc, widener *kind.Widener,
) (written int64, err error) {
	insertCtx, cancelFn := context.WithCancel(ctx)
	// We don't do "defer cancelFn" here. The cancelFn is passed
	// to recw, whose Wait method invokes it.

	recordCh, errCh, err := recw.Open(insertCtx, cancelFn, recMeta)
	if err != nil {
		cancelFn()
		return 0, err
	}

	if err = sendJSONARecords(insertCtx, recordCh, errCh, r, colNames, mungeFns, widener); err != nil {
		// Cancel before closing recordCh: a closed recordCh with ctx not
		// canceled tells recw to commit.
		cancelFn()
		close(recordCh)
		_, waitErr := recw.Wait()
		return 0, libsq.PreferWriterErr(err, waitErr)
	}

	close(recordCh)
	return recw.Wait()
}

// sendJSONARecords reads JSON records from r and sends them on recordCh. It
// doesn't close recordCh. Each record must have one field per element of
// mungeFns. Each record is also checked by widener before it is munged, and
// each munge func is applied via widener.Munge: if a munge func fails, and
// the field's column widens as a result, the field is sent as it is, to be
// kept when the caller alters the column. Otherwise the munge failure is
// reported with the column name (from colNames) and the 1-based number of
// the record, not counting blank lines.
func sendJSONARecords(ctx context.Context, recordCh chan<- record.Record, errCh <-chan error, r io.Reader,
	colNames []string, mungeFns []kind.MungeFunc, widener *kind.Widener,
) error {
	sc := scannerz.NewScanner(ctx, r)
	var (
		line    []byte
		err     error
		lineNum int
		rowNum  int
		// checkVals holds each record's values as detectColKindsJSONA
		// sampled them, for widener.
		checkVals []any
	)

	for sc.Scan() {
		if err = sc.Err(); err != nil {
			return errz.Err(err)
		}

		lineNum++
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
		if err = unmarshalNumbers(line, &rec); err != nil {
			return err
		}

		// detectColKindsJSONA checks the field count of the sampled lines
		// only.
		if len(rec) != len(mungeFns) {
			return errz.Errorf("jsona: inconsistent field count: expected %d but got %d at line %d",
				len(mungeFns), len(rec), lineNum)
		}

		checkVals = checkVals[:0]
		for _, v := range rec {
			checkVals = append(checkVals, maybeFloatToInt(v))
		}
		widener.Check(checkVals)

		for i := range rec {
			if mungeFns[i] == nil {
				continue
			}

			if rec[i], err = widener.Munge(mungeFns, i, rec[i], checkVals[i]); err != nil {
				colName := stringz.GenerateAlphaColName(i, true)
				if i < len(colNames) {
					colName = colNames[i]
				}
				return errz.Wrapf(err, "column %q, row %d", colName, rowNum)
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
// It also returns the detectors, which hold the samples, for use with
// kind.NewWidener.
func detectColKindsJSONA(ctx context.Context, r io.Reader, sampleSize int) ([]kind.Kind, []kind.MungeFunc,
	[]*kind.Detector, error,
) {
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
			return nil, nil, nil, ctx.Err()
		default:
		}

		if jLineCount >= sampleSize {
			break
		}

		if err = sc.Err(); err != nil {
			return nil, nil, nil, errz.Wrap(err, "jsona")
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
			return nil, nil, nil, errz.New("jsona: line does not begin with left bracket '['")
		}

		// If the line is JSONA, it should marshall into []any
		var vals []any
		if err = unmarshalNumbers(line, &vals); err != nil {
			return nil, nil, nil, err
		}

		if len(vals) == 0 {
			return nil, nil, nil, errz.Errorf("jsona: zero field count at line %d", totalLineCount)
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
			return nil, nil, nil, errz.Errorf("jsona: inconsistent field count: expected %d but got %d at line %d",
				len(kinds), len(vals), totalLineCount)
		}

		for i, val := range vals {
			val = maybeFloatToInt(val)
			detectors[i].Sample(val)
		}
	}

	if jLineCount == 0 {
		return nil, nil, nil, errz.New("jsona: empty JSONA input")
	}

	for i := range kinds {
		kinds[i], mungeFns[i], err = detectors[i].Detect()
		if err != nil {
			return nil, nil, nil, err
		}
		if kinds[i] == kind.Null {
			kinds[i] = kind.Text
		}
	}

	return kinds, mungeFns, detectors, nil
}
