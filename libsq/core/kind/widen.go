package kind

import (
	stdj "encoding/json"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/stringz"
)

// Widener checks the values of columns whose kinds were detected from a
// sample, such as the first rows of a file, against those kinds. A value that
// doesn't fit its column's kind, such as 1.5 in an Int column, means the column
// must widen to a kind that fits every value. Widener.Apply reports the kind
// that each column should be: the kind that would have been detected had every
// value been in the sample.
//
// A column whose sample held only nulls or blanks is created as Text, but its
// kind is not yet decided: a later value such as 42 makes it an Int column.
//
// Check doesn't check the values of a column of a time kind: such a value is
// parsed by the column's MungeFunc, and the caller passes a value that the
// MungeFunc can't parse to Widener.Misfit.
//
// Values already stored as the sampled kind may have been converted to fit
// it: a database can store "0001" in an int column as 1. So once Apply reports
// a change, the caller ingests the data again with the kinds that Apply
// returns, instead of altering the columns.
//
// The methods of a nil Widener do nothing. A Widener is not safe for
// concurrent use.
type Widener struct {
	kinds     []Kind
	detectors []*Detector

	// cands caches each detector's candidate kinds, so that checking a value
	// needn't look them up. An element is invalid after its detector samples
	// a value.
	cands []candidates

	// dirty is true for each column whose detector has sampled a value
	// passed to Check.
	dirty []bool
}

// NewWidener returns a Widener for columns whose kinds were detected by
// detectors. The kinds may differ from what the detectors report, for example
// where the caller has replaced Null with Text. Each detector must still hold
// the samples its kind was detected from: the Widener passes it each later
// value that would change it. The caller must not otherwise use the detectors
// after this call.
func NewWidener(kinds []Kind, detectors []*Detector) *Widener {
	return &Widener{
		kinds:     kinds,
		detectors: detectors,
		cands:     make([]candidates, len(kinds)),
		dirty:     make([]bool, len(kinds)),
	}
}

// Check checks each value of rec against the column at the same index. It
// must be passed each value the same way the column's detector was, for
// example after the same conversion. A value beyond the last column is
// ignored.
func (w *Widener) Check(rec []any) {
	if w == nil {
		return
	}

	for i, v := range rec {
		if i >= len(w.kinds) || i >= len(w.detectors) {
			return
		}

		if w.widens(i) && !w.candidates(i).keeps(v) {
			w.sample(i, v)
		}
	}
}

// CheckStrings is Check for a record of string values, such as a CSV record.
func (w *Widener) CheckStrings(rec []string) {
	if w == nil {
		return
	}

	for i, s := range rec {
		if i >= len(w.kinds) || i >= len(w.detectors) {
			return
		}

		if w.widens(i) && !w.candidates(i).keepsStr(s) {
			w.sample(i, s)
		}
	}
}

// Misfit tells w that value v of column i doesn't fit the column's kind,
// typically because the column's MungeFunc can't parse it. It returns true if
// the column's kind changes as a result, in which case the caller ingests the
// data again (see Apply), and can skip v for now. Otherwise, the caller should
// report the MungeFunc's error. The value must be passed the same way the
// column's detector was passed values.
func (w *Widener) Misfit(i int, v any) bool {
	if w == nil || i >= len(w.kinds) || i >= len(w.detectors) {
		return false
	}

	w.sample(i, v)
	k, _, err := w.detectors[i].Detect()
	return err == nil && finalKind(k) != w.kinds[i]
}

// widens returns true if Check checks the values of column i. A column of a
// time kind is checked by its MungeFunc instead: see Misfit.
func (w *Widener) widens(i int) bool {
	switch w.kinds[i] { //nolint:exhaustive
	case Time, Date, Datetime:
		return false
	default:
		return true
	}
}

// candidates returns the candidate kinds of column i's detector.
func (w *Widener) candidates(i int) *candidates {
	c := &w.cands[i]
	if !c.valid {
		*c = w.detectors[i].candidates()
	}
	return c
}

// sample samples v with column i's detector.
func (w *Widener) sample(i int, v any) {
	w.detectors[i].Sample(v)
	w.cands[i].valid = false
	w.dirty[i] = true
}

// Apply sets, for each column whose kind must change to fit the values passed
// to Check and Misfit, the column's element of kinds to the new kind, and its
// element of mungeFns, if any, to the new kind's MungeFunc. The elements of
// kinds and mungeFns are in column order; mungeFns may be shorter than kinds.
// Apply returns true if any kind changed, in which case the caller ingests the
// data again with the new kinds and MungeFuncs.
func (w *Widener) Apply(kinds []Kind, mungeFns []MungeFunc) (changed bool, err error) {
	if w == nil {
		return false, nil
	}

	for i, dirty := range w.dirty {
		if !dirty || i >= len(kinds) {
			continue
		}

		k, mungeFn, err := w.detectors[i].Detect()
		if err != nil {
			return false, err
		}

		if k = finalKind(k); k == w.kinds[i] {
			continue
		}

		kinds[i] = k
		if i < len(mungeFns) {
			mungeFns[i] = mungeFn
		}
		changed = true
	}

	return changed, nil
}

// finalKind returns k, or Text if k is Null or Unknown: an ingester creates a
// column of nulls as Text.
func finalKind(k Kind) Kind {
	if k == Null || k == Unknown {
		return Text
	}
	return k
}

// candidates is a snapshot of a Detector's state: the kinds it still
// considers, and the flags that affect what it detects.
type candidates struct {
	valid       bool
	dirty       bool
	foundString bool

	isInt, isDecimal, isFloat, isBool bool

	// isTime is true if any of the time kinds is a candidate.
	isTime bool

	// n is the count of candidate kinds.
	n int
}

// candidates returns a snapshot of d's candidate kinds.
func (d *Detector) candidates() candidates {
	return candidates{
		valid:       true,
		dirty:       d.dirty,
		foundString: d.foundString,
		isInt:       d.has(Int),
		isDecimal:   d.has(Decimal),
		isFloat:     d.has(Float),
		isBool:      d.has(Bool),
		isTime:      d.has(Time) || d.has(Date) || d.has(Datetime),
		n:           len(d.kinds),
	}
}

// keeps returns true if sampling v would leave the detector unchanged, so that
// it need not sample v. Sampling only ever rules out candidate kinds, so a
// value that rules out none of them can be skipped without changing what the
// detector detects, now or after later samples. It is a cheaper check than
// Sample, so that every value of a large source can be checked. It may return
// false for a value that would leave the detector unchanged, in which case the
// caller samples the value.
func (c *candidates) keeps(v any) bool {
	if v == nil {
		return true
	}

	if !c.dirty {
		// Any non-nil value marks the detector as dirty, which changes what
		// it detects.
		return false
	}

	// For a non-string value, Sample retains only the kinds that the value's
	// type can be, so the value keeps the detector unchanged if the detector
	// has no other candidates.
	switch v := v.(type) {
	case string:
		return c.keepsStr(v)
	case int, int8, int16, int32, int64:
		return !c.isBool && !c.isTime
	case float32, float64:
		return !c.isInt && !c.isBool && !c.isTime
	case decimal.Decimal:
		return !c.isInt && !c.isFloat && !c.isBool && !c.isTime
	case bool:
		return !c.isInt && !c.isDecimal && !c.isFloat && !c.isTime
	case time.Time:
		return !c.isInt && !c.isDecimal && !c.isFloat && !c.isBool
	case stdj.Number:
		return c.foundString && !c.isInt && !c.isFloat && !c.isBool && !c.isTime
	default:
		return c.n == 0
	}
}

// keepsStr is keeps for a string value. It checks s against each candidate
// kind, as Detector.doSampleString does.
func (c *candidates) keepsStr(s string) bool {
	if !c.dirty || !c.foundString {
		// Sampling s would mark the detector as dirty, or note that it found
		// a string, either of which changes what it detects.
		return false
	}

	if s == "" {
		// Sample ignores an empty string, apart from noting that it was a
		// string.
		return true
	}

	if c.isTime {
		// Checking a time kind costs as much as sampling.
		return false
	}

	// An integer literal is also a valid decimal and float literal, so for the
	// common case, a column of integers, one parse covers three kinds.
	isInt := false
	if c.isInt || c.isDecimal || c.isFloat {
		_, err := strconv.ParseInt(s, 10, 64)
		isInt = err == nil
	}

	if c.isInt && !isInt {
		return false
	}

	if c.isDecimal && !isInt {
		if strings.ContainsAny(s, "eE") {
			return false
		}
		if _, _, err := big.ParseFloat(s, 10, 64, 0); err != nil {
			return false
		}
	}

	if c.isFloat && !isInt {
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return false
		}
	}

	if c.isBool {
		if _, err := stringz.ParseBool(s); err != nil {
			return false
		}
	}

	return true
}
