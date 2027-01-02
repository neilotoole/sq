package csv

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"time"

	"github.com/neilotoole/sq/cli/output/csvw"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

var (
	_ files.TypeDetectFunc = DetectCSVOrTSV
	_ files.TypeDetectFunc = DetectCSV
	_ files.TypeDetectFunc = DetectTSV
)

const (
	initialSampleRows  = 100
	extendedSampleRows = 1000
)

// DetectCSVOrTSV compares both delimiters. It samples more rows on a confident
// tie, then prefers CSV if the scores are still equal. It prefers TSV if every
// row has two fields with either delimiter, because commas are common in text,
// and tabs aren't.
func DetectCSVOrTSV(ctx context.Context, newRdrFn files.NewReaderFunc) (drivertype.Type, float32, error) {
	csvScore, tsvScore, err := scoreDelimiters(ctx, newRdrFn, initialSampleRows)
	if err != nil {
		return drivertype.None, 0, err
	}
	if csvScore == tsvScore && csvScore >= scoreRagged {
		csvScore, tsvScore, err = scoreDelimiters(ctx, newRdrFn, extendedSampleRows)
		if err != nil {
			return drivertype.None, 0, err
		}
	}

	switch {
	case tsvScore > csvScore:
		return drivertype.TSV, tsvScore, nil
	case tsvScore == scoreTwoCols && csvScore == scoreTwoCols:
		return drivertype.TSV, tsvScore, nil
	case csvScore > 0:
		return drivertype.CSV, csvScore, nil
	default:
		return drivertype.None, 0, nil
	}
}

func scoreDelimiters(ctx context.Context, newRdrFn files.NewReaderFunc, maxRecords int) (
	csvScore, tsvScore float32, err error,
) {
	_, csvScore, err = detectType(ctx, drivertype.CSV, newRdrFn, maxRecords)
	if err != nil {
		return 0, 0, err
	}
	_, tsvScore, err = detectType(ctx, drivertype.TSV, newRdrFn, maxRecords)
	return csvScore, tsvScore, err
}

// DetectCSV implements files.TypeDetectFunc.
func DetectCSV(ctx context.Context, newRdrFn files.NewReaderFunc) (detected drivertype.Type, score float32,
	err error,
) {
	return detectType(ctx, drivertype.CSV, newRdrFn, initialSampleRows)
}

// DetectTSV implements files.TypeDetectFunc.
func DetectTSV(ctx context.Context, newRdrFn files.NewReaderFunc) (detected drivertype.Type,
	score float32, err error,
) {
	return detectType(ctx, drivertype.TSV, newRdrFn, initialSampleRows)
}

func detectType(ctx context.Context, typ drivertype.Type, newRdrFn files.NewReaderFunc, maxRecords int) (
	detected drivertype.Type, score float32, err error,
) {
	log := lg.FromContext(ctx)
	var r io.ReadCloser
	r, err = newRdrFn(ctx)
	if err != nil {
		return drivertype.None, 0, errz.Err(err)
	}
	defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r)

	delim := csvw.Comma
	if typ == drivertype.TSV {
		delim = csvw.Tab
	}

	cr := csv.NewReader(&crFilterReader{r: skipBOM(r)})
	cr.Comma = delim
	cr.FieldsPerRecord = -1

	score = isCSV(ctx, cr, maxRecords)
	if score > 0 {
		return typ, score, nil
	}

	return drivertype.None, 0, nil
}

const (
	scoreNo       float32 = 0
	scoreMaybe    float32 = 0.1
	scoreProbably float32 = 0.2
	// scoreTwoCols is above the files detection threshold (0.5) so that a
	// consistent two-column CSV/TSV with several rows is detected, while
	// staying below the score of structured formats such as JSON. Fewer rows
	// still score scoreProbably, because a couple of lines with one comma
	// each is common in prose.
	scoreTwoCols float32 = 0.6
	// minTwoColumnRows is the minimum number of records (including any
	// header) needed to score a consistent two-column input as scoreTwoCols.
	minTwoColumnRows = 3
	// scoreYes is less than 1.0 because other detectors
	// (e.g. XLSX) can be more confident.
	scoreYes float32 = 0.9
	// scoreRagged is above the files detection threshold, but below
	// scoreTwoCols. It's used when the records don't all have the same number
	// of fields, so that a delimiter that yields a consistent field count
	// (e.g. tab for a TSV whose values contain commas) beats one that doesn't,
	// even with only two columns.
	scoreRagged float32 = 0.55
	// scoreRaggedTabs is used instead of scoreRagged when every record has a
	// tab. It's above scoreTwoCols, because a tab in every row is stronger
	// evidence than one comma in every row. Such data is probably TSV with a
	// malformed row, which should be an error, not split at the commas.
	scoreRaggedTabs float32 = 0.65
)

// isCSV returns a score indicating the confidence that cr is reading
// legitimate CSV, where a score <= 0 is not CSV, a score >= 1 is definitely CSV.
func isCSV(ctx context.Context, cr *csv.Reader, maxRecords int) (score float32) {
	start := time.Now()
	defer func() {
		lg.FromContext(ctx).Debug("CSV detection complete", lga.Elapsed, time.Since(start), lga.Score, score)
	}()
	var recordCount, totalFieldCount int
	var avgFields float32
	firstFieldCount := -1
	consistent := true
	delimInEveryRecord := true

	for range maxRecords {
		select {
		case <-ctx.Done():
			return 0
		default:
		}

		rec, err := cr.Read()
		if err != nil {
			if errors.Is(err, io.EOF) && rec == nil {
				// This means end of data
				break
			}

			// It's a genuine error
			return scoreNo
		}
		totalFieldCount += len(rec)
		recordCount++
		if len(rec) < 2 {
			delimInEveryRecord = false
		}
		if firstFieldCount < 0 {
			firstFieldCount = len(rec)
		} else if len(rec) != firstFieldCount {
			consistent = false
		}
	}

	if recordCount == 0 {
		return scoreNo
	}

	avgFields = float32(totalFieldCount) / float32(recordCount)

	if recordCount == 1 {
		if avgFields <= 2 {
			return scoreMaybe
		}
		return scoreProbably
	}

	// recordCount >= 2
	switch {
	case avgFields <= 1:
		return scoreMaybe
	case avgFields <= 2:
		if consistent && recordCount >= minTwoColumnRows {
			return scoreTwoCols
		}
		return scoreProbably
	default:
		// avgFields > 2
		if consistent {
			return scoreYes
		}
		if delimInEveryRecord && cr.Comma == csvw.Tab {
			return scoreRaggedTabs
		}
		return scoreRagged
	}
}
