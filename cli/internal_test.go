package cli

// This file exports package constructs for testing.

var (
	DoCompleteAddLocationFile = locCompListFiles
	IsDefiniteFilePath        = isDefiniteFilePath
	LastHandlePart            = lastHandlePart
	RenderSQLSupportsFormat   = renderSQLSupportsFormat
	ErrBinaryFormatToTerminal = errBinaryFormatToTerminal
	FilterToAdvertisedParams  = filterToAdvertisedParams
	HumanizeError             = humanizeError
)

// PreprocessFlagArgVars preprocesses the flags of an implicit SLQ query.
func PreprocessFlagArgVars(args []string) ([]string, error) {
	return preprocessFlagArgVars(newRootCmd(), args, false)
}

// The legacy parsedLoc/plocStage parser was removed when
// completeAddLocation was rewritten on top of the LocationShape
// walker. The DoTestParseLocStage helper and the PlocStage type
// alias / Ploc* constants that formerly lived here are gone along
// with TestParseLoc_stage. Walker stage equivalents are exercised
// by TestWalk in libsq/driver/locshape_test.go.
