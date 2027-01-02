// Package headerdetect tells whether the first row of a table is a header row.
// Rules decide the clear cases, and a small model decides the rest. sq uses it
// through driver.DetectHeaderRow. The tools in tools/ml/header use it too, to
// train the model and to measure it, so that they can't differ from what sq does.
//
// The model is 400 decision trees in model.json, which runs in plain Go, without
// a network or any dependency. It looks at how the first row differs from the
// rows below it: the length of values, their share of digits and capitals,
// whether they repeat, and how many of their words are among 1,000 that column
// names often have, such as "name" and "id". Those are mostly English, so it was
// also trained on tables of made-up words in other scripts.
//
// See tools/ml/README.md for how to train and evaluate the model. It must be
// trained again if the features change.
package headerdetect

import "slices"

// Rule says which rule of Detect applies to a sample.
type Rule string

const (
	// RuleTooShort means that there are fewer than two rows, or that the first
	// row is empty. There's no header row.
	RuleTooShort Rule = "short"
	// RuleBlankBelow means that there are no values below the first row. There's
	// no header row.
	RuleBlankBelow Rule = "blank"
	// RuleRowNumbers means that only the first value of the first row is blank,
	// over a column that counts up by one from 0 or 1. It's a header row.
	RuleRowNumbers Rule = "index"
	// RuleYears means that the first row has three or more consecutive years as
	// names. It's a header row.
	RuleYears Rule = "years"
	// RulePercents means that the first row has two or more names that end in
	// "%", such as "25%" and "50%" for quartiles, over numbers that don't. It's
	// a header row.
	RulePercents Rule = "percents"
	// RuleDates means that the first row has two or more dates, times or months
	// over numbers, such as 2024-01-01 and 2024-01-02. It's a header row.
	RuleDates Rule = "dates"
	// RuleSteps means that the only numbers in the first row are three or more that
	// go up by the same step, such as 1, 2, 3, and that another value in it is of a
	// different kind from those below it. It's a header row.
	RuleSteps Rule = "steps"
	// RuleSureData means that the first row has a value that isn't a column name:
	// a date or an email address, say, if every column is text, or a null marker
	// such as "N/A", if no other value stands out. See isSureData. There's no
	// header row.
	RuleSureData Rule = "data"
	// RuleModel means that no rule applies, so the model decides.
	RuleModel Rule = "model"
)

// Analysis is what the rules make of a sample.
type Analysis struct {
	// Rule is the rule that applies.
	Rule Rule
	// Header is the answer, unless Rule is RuleModel.
	Header bool
	// Evidence is what the model gets from the rules, if Rule is RuleModel.
	Evidence Evidence
}

// Analyze applies the rules to the sample rows.
func Analyze(rows [][]string) (Analysis, error) {
	switch {
	case len(rows) < 2 || len(rows[0]) == 0:
		return Analysis{Rule: RuleTooShort}, nil
	case !hasAnyValueBelow(rows):
		return Analysis{Rule: RuleBlankBelow}, nil
	case hasRowNumbers(rows):
		return Analysis{Rule: RuleRowNumbers, Header: true}, nil
	}

	ev, err := headerEvidence(rows)
	if err != nil {
		return Analysis{}, err
	}
	switch {
	case ev.IsAllText() && slices.ContainsFunc(rows[0], isSureData):
		return Analysis{Rule: RuleSureData}, nil
	case hasYearNames(rows):
		return Analysis{Rule: RuleYears, Header: true}, nil
	case hasPercentNames(rows):
		return Analysis{Rule: RulePercents, Header: true}, nil
	case hasDateNames(rows):
		return Analysis{Rule: RuleDates, Header: true}, nil
	case ev == OtherKind && hasStepNames(rows):
		return Analysis{Rule: RuleSteps, Header: true}, nil
	case ev == SameKinds && slices.ContainsFunc(rows[0], isNullMarker):
		return Analysis{Rule: RuleSureData}, nil
	}
	return Analysis{Rule: RuleModel, Evidence: ev}, nil
}

// Detect reports whether the first of the sample rows is a header row, using the
// model that is built into sq.
//
// Some samples are clear enough for a rule. There's no header row if there are no
// values below the first row, or if every column is text and the first row has a
// date, an email address, a URL, a null marker or a number with an exponent; see
// isSureData. Nor is there one if the first row has a null marker, and no other
// value in it is of a different kind from those below it. It is a header row if
// only its first value is blank, over a column that counts up by one from 0 or 1,
// or if it has three or more consecutive years as names, or two or more names over
// numbers that end in "%", or that are dates, times or months; see hasRowNumbers,
// hasYearNames, hasPercentNames and hasDateNames. So it is if its
// only numbers are three or more that go up by the same step, such as 1, 2, 3, and
// another value is of a different kind from those below it; see hasStepNames.
//
// Otherwise the model decides, from how the first row differs from the rows
// below it, and from what headerEvidence finds.
//
// That can be wrong either way, mostly if every column is text and there are few
// rows.
func Detect(rows [][]string) (bool, error) {
	a, err := Analyze(rows)
	if err != nil || a.Rule != RuleModel {
		return a.Header, err
	}
	// Only now, as it takes a while to load.
	m, err := Default()
	if err != nil {
		return false, err
	}
	return m.Score(rows, a.Evidence) >= m.Threshold, nil
}
