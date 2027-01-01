package cli

import "github.com/neilotoole/sq/cli/output"

func exampleTblCopy() output.TblCopyResult {
	rows := int64(200)
	return output.TblCopyResult{
		Target: sakilaSource().Handle, FromTable: "actor", ToTable: "actor_copy",
		DataCopied: true, RowsAffected: &rows,
	}
}

func exampleTblCopyNoData() output.TblCopyResult {
	result := exampleTblCopy()
	result.DataCopied, result.RowsAffected = false, nil
	return result
}

func exampleTblTruncate() []output.TblTruncateResult {
	rows := int64(200)
	return []output.TblTruncateResult{
		{Target: sakilaSource().Handle, Table: "actor_copy", RowsAffected: &rows},
		{Target: "@sakila/dbx", Table: "film"},
	}
}
