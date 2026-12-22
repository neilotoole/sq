package csv

import (
	"context"
	"encoding/csv"
	"errors"
	"io"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
)

// detectColKinds detects the kinds of recs' columns. It also returns the
// detectors, which hold the samples, for use with kind.NewWidener.
// When rest is non-nil, include every remaining row in detection.
func detectColKinds(ctx context.Context, recs [][]string, rest *csv.Reader, decimals kind.DecimalRange,
) ([]kind.Kind, []kind.MungeFunc, []*kind.Detector, error) {
	if len(recs) == 0 || len(recs[0]) == 0 {
		return nil, nil, nil, errz.New("no records")
	}

	fieldCount := len(recs[0])

	detectors := make([]*kind.Detector, len(recs[0]))
	for i := range fieldCount {
		detectors[i] = kind.NewDetectorWithDecimal(decimals)
	}

	for i := range recs {
		for j := range recs[i] {
			detectors[j].Sample(recs[i][j])
		}
	}

	for rest != nil {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, errz.Err(err)
		}
		row, err := rest.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, nil, errz.Err(err)
		}
		for j, v := range row {
			detectors[j].Sample(v)
		}
	}

	kinds := make([]kind.Kind, fieldCount)
	mungers := make([]kind.MungeFunc, fieldCount)

	var err error
	for i := range detectors {
		kinds[i], mungers[i], err = detectors[i].Detect()
		if err != nil {
			return nil, nil, nil, err
		}
	}

	return kinds, mungers, detectors, nil
}
