package csv

import (
	"context"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
)

// hasHeaderRow returns true if a header row is explicitly
// set in opts, or if detectHeaderRow detects that the first
// row of recs seems to be a header.
func hasHeaderRow(ctx context.Context, recs [][]string, opts options.Options) (bool, error) {
	if driver.OptIngestHeader.IsSet(opts) {
		b := driver.OptIngestHeader.Get(opts)
		lg.FromContext(ctx).Debug("CSV ingest header explicitly specified: skipping header detection",
			lga.Key, driver.OptIngestHeader.Key(),
			lga.Val, b)
		return b, nil
	}

	return detectHeaderRow(recs)
}

// detectHeaderRow returns true if recs has a header row.
// The recs arg should be regularly shaped: each rec should
// have the same number of fields.
func detectHeaderRow(recs [][]string) (hasHeader bool, err error) {
	if len(recs) < 2 {
		// If zero records, obviously no header row.
		// If one record... well, is there any way of determining if
		// it's a header row or not? Probably best to treat it as a data row.
		return false, nil
	}

	firstRowHash, err := calcKindHash(recs[0:1])
	if err != nil {
		return false, err
	}

	remainderHash, err := calcKindHash(recs[1:])
	if err != nil {
		return false, err
	}

	if firstRowHash != remainderHash {
		return true, nil
	}

	return false, nil
}

// calcKindHash returns a hash of the kinds of recs' columns. It counts
// kind.UUID as kind.Text, so that header detection behaves as it did
// before kind.UUID existed. Otherwise a headerless file whose first row
// has a UUID (or a blank) in a column where later rows have free text (or
// UUIDs) would look like it has a header, and the first data row would be
// lost.
//
// It also counts numeric kinds (kind.Int, kind.Float, kind.Decimal) as the
// same kind, so a headerless file whose first row has a whole number in a
// column whose later values have decimals or scientific notation (or vice
// versa) isn't taken for a header.
func calcKindHash(recs [][]string) (string, error) {
	if len(recs) == 0 || len(recs[0]) == 0 {
		return "", errz.New("no records")
	}

	fieldCount := len(recs[0])

	detectors := make([]*kind.Detector, len(recs[0]))
	for i := range fieldCount {
		detectors[i] = kind.NewDetector()
	}

	for i := range recs {
		for j := range recs[i] {
			detectors[j].Sample(recs[i][j])
		}
	}

	kinds := make([]string, len(detectors))
	for i := range detectors {
		k, _, err := detectors[i].Detect()
		if err != nil {
			return "", err
		}
		kinds[i] = headerDetectKind(k).String()
	}

	return strings.Join(kinds, "|"), nil
}

// headerDetectKind normalizes column kinds for header detection.
// It maps kind.UUID to kind.Text and numeric kinds (kind.Int, kind.Decimal)
// to kind.Float so variations among text-like or numeric values don't cause
// a first data row to be mistaken for a header.
func headerDetectKind(k kind.Kind) kind.Kind {
	switch k { //nolint:exhaustive
	case kind.UUID:
		return kind.Text
	case kind.Int, kind.Decimal:
		return kind.Float
	default:
		return k
	}
}
