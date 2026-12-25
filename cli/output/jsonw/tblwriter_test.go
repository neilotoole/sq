package jsonw_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
)

func TestTblWriter(t *testing.T) {
	t.Parallel()

	t.Run("copied", func(t *testing.T) {
		t.Parallel()

		rows := int64(2)
		buf := &bytes.Buffer{}
		pr := output.NewPrinting()
		pr.EnableColor(false)
		w := jsonw.NewTblWriter(buf, pr)
		err := w.Copied(output.TblCopyResult{
			From:       "@demo.t",
			To:         "@demo.t_copy",
			Data:       true,
			RowsCopied: &rows,
		})
		require.NoError(t, err)
		require.True(t, json.Valid(buf.Bytes()), buf.String())

		var got struct {
			From       string `json:"from"`
			To         string `json:"to"`
			Data       bool   `json:"data"`
			RowsCopied *int64 `json:"rows_copied"`
		}
		require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
		require.Equal(t, "@demo.t", got.From)
		require.Equal(t, "@demo.t_copy", got.To)
		require.True(t, got.Data)
		require.NotNil(t, got.RowsCopied)
		require.Equal(t, int64(2), *got.RowsCopied)
	})

	t.Run("copied unsupported count", func(t *testing.T) {
		t.Parallel()

		buf := &bytes.Buffer{}
		pr := output.NewPrinting()
		pr.EnableColor(false)
		w := jsonw.NewTblWriter(buf, pr)
		err := w.Copied(output.TblCopyResult{
			From: "@demo.t",
			To:   "@demo.t_copy",
			Data: true,
		})
		require.NoError(t, err)
		require.True(t, json.Valid(buf.Bytes()), buf.String())

		var got map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
		require.Contains(t, got, "rows_copied")
		require.Nil(t, got["rows_copied"])
	})

	t.Run("truncated multiple is one document", func(t *testing.T) {
		t.Parallel()

		one := int64(1)
		seven := int64(7)
		buf := &bytes.Buffer{}
		pr := output.NewPrinting()
		pr.EnableColor(false)
		w := jsonw.NewTblWriter(buf, pr)
		err := w.Truncated([]output.TblTruncateResult{
			{Target: "@demo", Table: "t1", RowsAffected: &one},
			{Target: "@demo", Table: "t2", RowsAffected: &seven},
			{Target: "@demo", Table: "t3"},
		})
		require.NoError(t, err)
		require.True(t, json.Valid(buf.Bytes()), buf.String())

		var got []struct {
			Target       string `json:"target"`
			Table        string `json:"table"`
			RowsAffected *int64 `json:"rows_affected"`
		}
		require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
		require.Len(t, got, 3)
		require.Equal(t, "@demo", got[0].Target)
		require.Equal(t, "t1", got[0].Table)
		require.Equal(t, int64(1), *got[0].RowsAffected)
		require.Equal(t, "t2", got[1].Table)
		require.Equal(t, int64(7), *got[1].RowsAffected)
		require.Equal(t, "t3", got[2].Table)
		require.Nil(t, got[2].RowsAffected)
	})
}
