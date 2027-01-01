package xlsx

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/samber/lo"
	excelize "github.com/xuri/excelize/v2"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
)

const msgCloseRowIter = "Close Excel row iterator"

// sheetTable maps a sheet to a database table.
type sheetTable struct {
	sheet             *xSheet
	def               *schema.Table
	colIngestMungeFns []kind.MungeFunc
	// colDetectors holds the kind detector for each column, which holds the
	// sample that the column's kind was detected from. It is nil if the sheet
	// has no data rows.
	colDetectors []*kind.Detector
	hasHeaderRow bool
}

// xSheet encapsulates access to a worksheet.
type xSheet struct {
	file *excelize.File
	// displayed holds the sample rows of the same sheet as Excel displays them,
	// while sampleRows has the values. A header cell can be a number or date, and
	// the user knows the column by the text that they see, such as "Jan-24".
	displayed  *xSheet
	name       string
	sampleRows [][]string
	// firstSampleRow is the index in the sheet of the first row in sampleRows.
	firstSampleRow int
	// sampleRowsMaxWidth is the width of the widest row in sampleRows.
	sampleRowsMaxWidth int
}

// loadSampleRows loads up to sampleSize non-empty rows, storing them to
// xSheet.sampleRows. Empty rows are skipped, and don't count toward
// sampleSize. The row count may be less than sampleSize, if the sheet
// doesn't have that many non-empty rows.
func (xs *xSheet) loadSampleRows(iter rowIter, sampleSize int) error {
	var err error
	for i := 0; len(xs.sampleRows) < sampleSize && iter.Next(); i++ {
		var cells []string
		if cells, err = iter.Columns(); err != nil {
			return errw(err)
		}

		if langz.IsSliceZeroed(cells) {
			continue
		}

		if len(xs.sampleRows) == 0 {
			xs.firstSampleRow = i
		}
		xs.sampleRows = append(xs.sampleRows, cells)
		if len(cells) > xs.sampleRowsMaxWidth {
			xs.sampleRowsMaxWidth = len(cells)
		}
	}

	langz.AlignMatrixWidth(xs.sampleRows, "")

	return errz.Wrap(iter.Error(), "excel: sheet iterator")
}

// ingestXLSX loads the data in xfile into destGrip.
// If includeSheetNames is non-empty, only the named sheets are ingested.
func ingestXLSX(ctx context.Context, src *source.Source, destGrip driver.Grip, xfile *excelize.File) error {
	log := lg.FromContext(ctx)
	start := time.Now()
	log.Debug("Beginning import from XLSX",
		lga.Src, src,
		lga.Target, destGrip.Source())

	var sheets []*xSheet

	srcIngestHeader := getSrcIngestHeader(src.Options)
	sheetNames := xfile.GetSheetList()
	sheets = make([]*xSheet, len(sheetNames))
	for i := range sheetNames {
		sheets[i] = &xSheet{file: xfile, name: sheetNames[i]}
		if err := sheets[i].loadDisplayed(ctx, srcIngestHeader); err != nil {
			return err
		}
	}

	if err := useCellValues(xfile); err != nil {
		return err
	}

	sheetTbls, err := buildSheetTables(ctx, srcIngestHeader, sheets, destGrip.SQLDriver().Dialect())
	if err != nil {
		return err
	}

	bar := progress.FromContext(ctx).NewUnitTotalCounter(
		"Ingesting sheets",
		"",
		int64(len(sheetTbls)),
	)
	defer bar.Stop()

	for _, sheetTbl := range sheetTbls {
		if sheetTbl == nil {
			// tblDef can be nil if its sheet is empty (has no data).
			continue
		}

		var db *sql.DB
		if db, err = destGrip.DB(ctx); err != nil {
			return err
		}

		if err = destGrip.SQLDriver().CreateTable(ctx, db, sheetTbl.def); err != nil {
			return err
		}
	}

	log.Debug("Tables created (but not yet populated)",
		lga.Count, len(sheetTbls),
		lga.Target, destGrip.Source(),
		lga.Elapsed, time.Since(start))

	var ingestCount, skipped int
	for i := range sheetTbls {
		debugz.DebugSleep(ctx)

		if sheetTbls[i] == nil {
			// tblDef can be nil if its sheet is empty (has no data).
			skipped++
			bar.Incr(1)
			continue
		}

		if err = ingestSheetToTable(ctx, destGrip, sheetTbls[i]); err != nil {
			return err
		}
		ingestCount++
		bar.Incr(1)
	}

	log.Debug(
		"Sheets ingested",
		lga.Count, ingestCount,
		"skipped", skipped,
		lga.From, src,
		lga.To, destGrip.Source(),
		lga.Elapsed, time.Since(start),
	)

	return nil
}

// ingestSheetToTable imports the sheet data into the appropriate table
// in destGrip. The scratch table must already exist.
func ingestSheetToTable(ctx context.Context, destGrip driver.Grip, sheetTbl *sheetTable) error {
	var (
		log       = lg.FromContext(ctx)
		startTime = time.Now()
		sheet     = sheetTbl.sheet
		tblDef    = sheetTbl.def
	)

	rows, err := sheet.file.Rows(sheet.name)
	if err != nil {
		return errw(err)
	}
	defer lg.WarnIfCloseError(log, msgCloseRowIter, rows)

	w := libsq.NewIngestWriter(fmt.Sprintf("Ingest {%s}", sheet.name), destGrip, tblDef, libsq.IngestOptions{
		Detectors:  sheetTbl.colDetectors,
		MungeFuncs: sheetTbl.colIngestMungeFns,
	})
	inserted, err := insertSheetRows(ctx, w, cellIter{rows}, sheetTbl)
	if err != nil {
		return err
	}

	log.Debug("Inserted rows from sheet into table",
		lga.Count, inserted,
		laSheet, sheet.name,
		lga.Target, source.Target(destGrip.Source(), tblDef.Name),
		lga.Elapsed, time.Since(startTime))

	return nil
}

// rowIter iterates over the rows of a sheet. It is implemented by
// *excelize.Rows, and exists so that tests can supply a fake.
type rowIter interface {
	Next() bool
	Columns(opts ...excelize.Options) ([]string, error)
	Error() error
}

// insertSheetRows sends the data rows of sheetTbl to w, skipping empty rows
// and the header. An iterator error must cancel the write before it commits.
func insertSheetRows(ctx context.Context, w libsq.RecordWriter, iter rowIter, sheetTbl *sheetTable) (int64, error) {
	read := func(ctx context.Context, send func(record.Record) error) error {
		// The header is the first non-empty row, as in loadSampleRows.
		// There may be blank rows above it (gh1420).
		headerSkipped := !sheetTbl.hasHeaderRow
		for i := 0; iter.Next(); i++ {
			cells, err := iter.Columns()
			if err != nil {
				return errw(err)
			}
			if langz.IsSliceZeroed(cells) {
				continue
			}
			if !headerSkipped {
				headerSkipped = true
				continue
			}

			rec := rowToRecord(ctx, len(sheetTbl.def.Cols), sheetTbl.sheet.name, i, cells)
			if err = send(rec); err != nil {
				return err
			}
		}
		return errz.Wrap(iter.Error(), "excel: sheet iterator")
	}
	return libsq.WriteIngestRecords(ctx, w, sheetTbl.def, nil, read)
}

// buildSheetTables executes buildSheetTable for each sheet. If sheet is
// empty (has no data), the sheetTable element for that sheet will be nil.
func buildSheetTables(ctx context.Context, srcIngestHeader *bool, sheets []*xSheet,
	dl dialect.Dialect,
) ([]*sheetTable, error) {
	sheetTbls := make([]*sheetTable, len(sheets))

	g, gCtx := errgroup.WithContext(ctx)
	for i := range sheets {
		g.Go(func() error {
			select {
			case <-gCtx.Done():
				return gCtx.Err()
			default:
			}

			sheetTbl, err := buildSheetTable(gCtx, srcIngestHeader, sheets[i], dl)
			if err != nil {
				if errz.Has[driver.EmptyDataError](err) {
					// If the sheet has no data, we log it and skip it.
					lg.FromContext(ctx).Warn("Excel sheet has no data",
						laSheet, sheets[i].name,
						lga.Err, err)
					return nil
				}
				return err
			}
			sheetTbls[i] = sheetTbl
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	// Remove any nil sheets (which can happen if the sheet is empty).
	sheetTbls = lo.Compact(sheetTbls)

	return sheetTbls, nil
}

// getSrcIngestHeader returns nil if driver.OptIngestHeader is not set,
// and has the value of the opt if set.
func getSrcIngestHeader(o options.Options) *bool {
	if driver.OptIngestHeader.IsSet(o) {
		b := driver.OptIngestHeader.Get(o)
		return &b
	}

	return nil
}

// buildSheetTable constructs a table definition for the given sheet, and returns
// a model of the table, or an error. If the sheet is empty, (nil,nil)
// is returned. If srcIngestHeader is nil, the function attempts
// to detect if the sheet has a header row.
// If the sheet has no data, errz.EmptyDataError is returned.
func buildSheetTable(ctx context.Context, srcIngestHeader *bool, sheet *xSheet,
	dl dialect.Dialect,
) (*sheetTable, error) {
	log := lg.FromContext(ctx)

	sampleSize := driver.OptIngestSampleSize.Get(options.FromContext(ctx))
	if srcIngestHeader != nil && *srcIngestHeader && sampleSize < math.MaxInt {
		// An explicit header row doesn't count toward the sample. Otherwise,
		// with a sample size of 1, the sample would hold only the header, and
		// every column would be typed as text.
		sampleSize++
	}
	rows, openErr := sheet.file.Rows(sheet.name)
	if openErr != nil {
		return nil, errw(openErr)
	}
	defer lg.WarnIfCloseError(log, msgCloseRowIter, rows)
	iter := cellIter{rows}
	if err := sheet.loadSampleRows(iter, sampleSize); err != nil {
		return nil, err
	}

	if len(sheet.sampleRows) == 0 {
		return nil, driver.NewEmptyDataError("excel: sheet {%s} has no row data", sheet.name)
	}

	if sheet.sampleRowsMaxWidth == 0 {
		return nil, driver.NewEmptyDataError("excel: sheet {%s} has no column data", sheet.name)
	}

	var hasHeader bool
	if srcIngestHeader != nil {
		hasHeader = *srcIngestHeader
	} else {
		var err error
		if hasHeader, err = detectHeaderRow(sheet); err != nil {
			return nil, err
		}

		log.Debug("Detect header row for sheet", laSheet, sheet.name, lga.Val, hasHeader)
	}

	maxCols := sheet.sampleRowsMaxWidth
	if maxCols == 0 {
		log.Warn("sheet is empty: skipping", laSheet, sheet.name)
		return nil, nil //nolint:nilnil
	}

	colNames := make([]string, maxCols)
	colKinds := make([]kind.Kind, maxCols)
	colIngestMungeFns := make([]kind.MungeFunc, maxCols)
	var colDetectors []*kind.Detector

	firstDataRow := 0

	// sheet is non-empty

	// Set up the column names
	if hasHeader {
		firstDataRow = 1
		copy(colNames, sheet.firstRowText())
	} else {
		for i := range maxCols {
			colNames[i] = stringz.GenerateAlphaColName(i, false)
		}
	}

	// Set up the column types
	if firstDataRow >= len(sheet.sampleRows) {
		// the sheet contains only one row (the header row). Let's
		// explicitly set the column type nonetheless
		for i := range maxCols {
			colKinds[i] = kind.Text
		}
	} else {
		// we have at least one data row, let's get the column types
		var err error
		var rest rowIter
		if !dl.CanWidenIngest {
			rest = iter
		}
		colKinds, colIngestMungeFns, colDetectors, err = detectSheetColumnKinds(
			ctx, sheet, firstDataRow, rest, dl.IngestDecimal,
		)
		if err != nil {
			return nil, err
		}
	}

	colNames, colKinds = syncColNamesKinds(colNames, colKinds)

	var err error
	if colNames, err = driver.MungeIngestColNames(ctx, colNames); err != nil {
		return nil, err
	}

	tblDef := &schema.Table{Name: sheet.name}
	cols := make([]*schema.Column, len(colNames))
	for i, colName := range colNames {
		cols[i] = &schema.Column{Table: tblDef, Name: colName, Kind: colKinds[i]}
	}
	tblDef.Cols = cols
	lg.FromContext(ctx).Debug("Built table def",
		laSheet, sheet.name,
		"cols", strings.Join(colNames, ", "))

	return &sheetTable{
		sheet:             sheet,
		def:               tblDef,
		hasHeaderRow:      hasHeader,
		colIngestMungeFns: colIngestMungeFns,
		colDetectors:      colDetectors,
	}, nil
}

// syncColNamesKinds ensures that column names and kinds are in
// a working state vis-à-vis each other. Notably if a colName is
// empty and its equivalent kind is kind.Null, that element
// is filtered out.
func syncColNamesKinds(colNames []string, colKinds []kind.Kind) (names []string, kinds []kind.Kind) {
	// Allow for the case of "phantom" columns. That is,
	// columns with entirely empty data.
	// Note: not sure if this scenario is now reachable
	if len(colKinds) < len(colNames) {
		colNames = colNames[0:len(colKinds)]
	}

	for i := range colNames {
		// Filter out the case where the column name is empty
		// and the kind is kind.Null or kind.Unknown.
		if colNames[i] == "" && (colKinds[i] == kind.Null || colKinds[i] == kind.Unknown) {
			continue
		}

		names = append(names, colNames[i])
		kinds = append(kinds, colKinds[i])
	}

	colNames = names
	colKinds = kinds

	// Check that we don't have any unnamed columns (empty header)
	for i := 0; i < len(colNames); i++ {
		if colNames[i] == "" {
			// Empty col name... possibly we should just throw
			// an error, but instead we'll try to generate a col name.
			colName := stringz.GenerateAlphaColName(i, false)
			for stringz.InSlice(colNames[0:i], colName) {
				// If colName already exists, just append an
				// underscore and try again.
				colName += "_"
			}
			colNames[i] = colName
		}
	}

	for i := range colKinds {
		if colKinds[i] == kind.Null || colKinds[i] == kind.Unknown {
			colKinds[i] = kind.Text
		}
	}

	return colNames, colKinds
}

// rowToRecord returns a row of the sampled width, with nil for empty cells.
func rowToRecord(ctx context.Context, width int, sheetName string, rowi int, cells []string) record.Record {
	rec := make(record.Record, width)
	for i, str := range cells {
		if i >= width {
			lg.FromContext(ctx).Warn(
				"Skipping additional cells because there's more cells than expected",
				laSheet, sheetName,
				lga.Col, fmt.Sprintf("%d:%d", rowi, i),
				lga.Count, len(cells),
				lga.Expected, width,
			)
			break
		}
		if str != "" {
			rec[i] = str
		}
	}
	return rec
}
