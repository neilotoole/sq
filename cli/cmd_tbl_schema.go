package cli

import (
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/schemagen"
)

func tblCopyContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title:       "sq tbl copy @sakila/pg.actor --json",
		Description: "The source table, the new table, and the number of rows copied.",
		Root: schemagen.RootOf[output.TblCopyResult]().
			WithConstraints(rowsAffectedConstraints()...).
			WithExamples(exampleTblCopy(), exampleTblCopyNoData()),
	}}
}

func tblTruncateContracts() []schemagen.Contract {
	tbl := schemagen.ModelOf[output.TblTruncateResult]("TruncatedTable", "A table that was truncated.").
		WithConstraints(rowsAffectedConstraints()...)
	return []schemagen.Contract{{
		Title: "sq tbl truncate @sakila/pg.actor_copy --json",
		Description: "The truncated tables, in the order that they were given. " +
			"If the command fails partway, these are the tables truncated before that.",
		Root: schemagen.RootOf[[]output.TblTruncateResult](tbl).
			WithConstraints(schemagen.MinItems("", 1)).
			WithExamples(exampleTblTruncate()),
	}}
}

// rowsAffectedConstraints returns the rules for the rows_affected field. The
// minimum must come first, because OrNull replaces the integer type.
func rowsAffectedConstraints() []schemagen.Constraint {
	const field = "rows_affected"
	return []schemagen.Constraint{schemagen.Minimum(field, 0), schemagen.OrNull(field)}
}
