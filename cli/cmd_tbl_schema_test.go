package cli_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// testTblSchemas validates the output of "sq tbl copy" and "sq tbl truncate".
func testTblSchemas(t *testing.T, v outputValidator) {
	t.Helper()
	const copySchema, truncateSchema = "tbl/tbl-copy", "tbl/tbl-truncate"

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	newTbl := func() string {
		tbl := stringz.UniqTableName(sakila.TblActor)
		t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
		return src.Handle + "." + tbl
	}
	tbl1, tbl2 := newTbl(), newTbl()
	exec := func(args ...string) ([]byte, error) {
		tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
		err := tr.Exec(append(args, "-jM")...)
		return tr.Out.Bytes(), err
	}

	out, err := exec("tbl", "copy", src.Handle+".actor", tbl1)
	require.NoError(t, err)
	v.validate(t, copySchema, out)
	out, err = exec("tbl", "copy", src.Handle+".actor", tbl2, "--data=false")
	require.NoError(t, err)
	require.Contains(t, string(out), `"rows_affected": null`)
	v.validate(t, copySchema, out)

	out, err = exec("tbl", "truncate", tbl1, tbl2)
	require.NoError(t, err)
	v.validate(t, truncateSchema, out)
	// After a partial failure, the output is still valid.
	out, err = exec("tbl", "truncate", tbl1, src.Handle+".no_such_table")
	require.Error(t, err)
	v.validate(t, truncateSchema, out)

	// SQLite always has a count, so use the writer for an unknown one.
	var buf bytes.Buffer
	pr := output.NewPrinting()
	pr.EnableColor(false)
	w := jsonw.NewTblWriter(&buf, pr)
	require.NoError(t, w.Truncated(output.TblTruncateResult{Target: src.Handle, Table: "actor"}))
	require.NoError(t, w.TruncateDone())
	require.Contains(t, buf.String(), `"rows_affected": null`)
	v.validate(t, truncateSchema, buf.Bytes())

	for name, data := range map[string]string{
		"missing_count":  `{"target": "@s", "from_table": "a", "to_table": "b", "data_copied": true}`,
		"negative_count": `{"target": "@s", "from_table": "a", "to_table": "b", "data_copied": true, "rows_affected": -1}`,
	} {
		t.Run("copy_"+name, func(t *testing.T) { v.checkOutput(t, copySchema, []byte(data), false) })
	}
	for name, data := range map[string]string{
		"empty":          `[]`,
		"missing_count":  `[{"target": "@s", "table": "a"}]`,
		"negative_count": `[{"target": "@s", "table": "a", "rows_affected": -1}]`,
		"not_array":      `{"target": "@s", "table": "a", "rows_affected": 1}`,
	} {
		t.Run("truncate_"+name, func(t *testing.T) { v.checkOutput(t, truncateSchema, []byte(data), false) })
	}
}
