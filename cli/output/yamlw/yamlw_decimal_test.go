package yamlw_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

func TestRecordWriter_DecimalAsNumber(t *testing.T) {
	t.Run("string_mode_default", func(t *testing.T) {
		got := renderDecimalYAML(t, false, "100.5")
		require.Contains(t, got, `amount: "100.5"`)
	})

	t.Run("number_mode", func(t *testing.T) {
		got := renderDecimalYAML(t, true, "100.5")
		require.Contains(t, got, "amount: 100.5")
		require.NotContains(t, got, `"100.5"`)
	})

	// The integer doesn't fit in 64 bits.
	const big = "123456789012345678901234567890"
	t.Run("string_mode_big", func(t *testing.T) {
		require.Equal(t, "- amount: \""+big+"\"\n", renderDecimalYAML(t, false, big))
	})

	t.Run("number_mode_big", func(t *testing.T) {
		require.Equal(t, "- amount: "+big+"\n", renderDecimalYAML(t, true, big))
		require.Equal(t, "- amount: -"+big+"\n", renderDecimalYAML(t, true, "-"+big))
	})
}

func renderDecimalYAML(t *testing.T, asNumber bool, amount string) string {
	t.Helper()
	ctx := context.Background()
	recMeta := testh.NewRecordMeta([]string{"amount"}, []kind.Kind{kind.Decimal})
	recs := []record.Record{{decimal.RequireFromString(amount)}}

	buf := &bytes.Buffer{}
	pr := output.NewPrinting()
	pr.EnableColor(false)
	pr.DecimalAsNumber = asNumber

	w := yamlw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Flush(ctx))
	require.NoError(t, w.Close(ctx))
	return buf.String()
}
