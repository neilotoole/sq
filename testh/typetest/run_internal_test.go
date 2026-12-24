package typetest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestServerVersion verifies that only the handles in sakila.Versionless may
// have no server version. For any other, no version is a failure.
func TestServerVersion(t *testing.T) {
	dbSemver := func(ver string, err error) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return ver, err }
	}

	for _, handle := range sakila.AllHandles() {
		t.Run(handle, func(t *testing.T) {
			if slices.Contains(sakila.Versionless(), handle) {
				ver, err := serverVersion(t.Context(), handle, func(context.Context) (string, error) {
					t.Error("the version must not be read")
					return "v1.0.0", nil
				})
				require.NoError(t, err)
				require.Empty(t, ver)
				return
			}

			ver, err := serverVersion(t.Context(), handle, dbSemver("v8.0.36", nil))
			require.NoError(t, err)
			require.Equal(t, "v8.0.36", ver)

			errBoom := errors.New("boom")
			_, err = serverVersion(t.Context(), handle, dbSemver("", errBoom))
			require.ErrorIs(t, err, errBoom)

			for _, invalid := range []string{"", "8.0", "nope"} {
				_, err = serverVersion(t.Context(), handle, dbSemver(invalid, nil))
				require.ErrorContains(t, err, "source "+handle+": invalid server version {"+invalid+"}")
			}
		})
	}
}

func TestDiffValue(t *testing.T) {
	m := NotNullOf[int64]()
	testCases := []struct {
		name    string
		want    any
		got     any
		wantErr string // empty: no error
	}{
		{name: "matcher_pass", want: m, got: int64(1)},
		{name: "matcher_null", want: m, got: nil, wantErr: "want non-NULL int64"},
		{name: "matcher_type", want: m, got: float64(1), wantErr: "got float64"},
		{name: "equal", want: int64(7), got: int64(7)},
		{name: "equal_bytes", want: []byte("se"), got: []byte("se")},
		{name: "equal_nil", want: nil, got: nil},
		{name: "type_mismatch", want: int64(7), got: float64(7), wantErr: "want int64(7), got float64(7)"},
		{name: "value_mismatch", want: "seven", got: "eight", wantErr: `want "seven", got "eight"`},
		{
			name:    "stringer",
			want:    decimal.RequireFromString("999.99"),
			got:     decimal.RequireFromString("1"),
			wantErr: "want decimal.Decimal(999.99), got decimal.Decimal(1)",
		},
		{name: "null_mismatch", want: int64(7), got: nil, wantErr: "want int64(7), got <nil>"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := diffValue(tc.want, tc.got)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestDiffTable(t *testing.T) {
	require.Empty(t, diffTable("TableMetadata", &metadata.Table{Name: "t1"}, nil))

	msgs := diffTable("SourceMetadata", &metadata.Table{
		Name:             "t1",
		ViewDefinition:   "x",
		Triggers:         []*metadata.Trigger{{Name: "trg"}},
		CheckConstraints: []*metadata.CheckConstraint{{Clause: "a > 0"}},
	}, nil)
	require.Len(t, msgs, 3)
	for i, field := range []string{"view_definition", "triggers", "check_constraints"} {
		require.Contains(t, msgs[i], field)
		require.Contains(t, msgs[i], "SourceMetadata")
		require.Contains(t, msgs[i], "t1")
	}

	// Expected CHECK constraints match in any order.
	tbl := &metadata.Table{Name: "t1", CheckConstraints: []*metadata.CheckConstraint{
		{Clause: "json_valid(`b`)"}, {Clause: "json_valid(`a`)"},
	}}
	require.Empty(t, diffTable("TableMetadata", tbl, []string{"json_valid(`a`)", "json_valid(`b`)"}))

	// A missing or extra one is reported.
	msgs = diffTable("TableMetadata", tbl, []string{"json_valid(`a`)"})
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], "check_constraints")
	msgs = diffTable("TableMetadata", &metadata.Table{Name: "t1"}, []string{"json_valid(`a`)"})
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0], "check_constraints")
}

func Test_diffColumns(t *testing.T) {
	c := Case{Name: "x", Decl: "VARCHAR(16)", Variants: []Variant{NotNull}, Want: Want{
		BaseType: Is("varchar"), ColumnType: Is("varchar(16)"), Kind: Is(kind.Text),
	}}
	cols, err := Resolve([]Case{c}, "v9.1.0")
	require.NoError(t, err)
	tbl := &metadata.Table{Columns: []*metadata.Column{
		{Name: "row_id", BaseType: "int", ColumnType: "int", Kind: kind.Int},
		{Name: "col_x", BaseType: "varchar", ColumnType: "varchar(16)", Kind: kind.Text},
	}}

	// No rebuild rule: only DiffMeta's checks, against the column after
	// row_id.
	require.Equal(t, [][]string{nil}, diffColumns("TableMetadata", Config{}, "v9.1.0", tbl, cols))

	// A rule that rebuilds wrongly is reported, after DiffMeta's messages.
	cfg := Config{Rebuild: func(f TypeFields) string { return f.BaseType }}
	tbl.Columns[1].Kind = kind.Int
	msgs := diffColumns("TableMetadata", cfg, "v9.1.0", tbl, cols)
	require.Len(t, msgs, 1)
	require.Len(t, msgs[0], 2)
	require.Contains(t, msgs[0][0], "kind: want text, got int")
	require.Contains(t, msgs[0][1], `column_type rebuilt from {"base_type":"varchar","nullable":false}: `+
		`want "varchar(16)", got "varchar"`)

	// An exempt column skips only the rebuild: DiffMeta's checks still run.
	exempt := c
	exempt.Want.RebuildExempt = Is("free-form name (#1365)")
	cols, err = Resolve([]Case{exempt}, "v9.1.0")
	require.NoError(t, err)
	msgs = diffColumns("TableMetadata", cfg, "v9.1.0", tbl, cols)
	require.Len(t, msgs, 1)
	require.Len(t, msgs[0], 1)
	require.Contains(t, msgs[0][0], "kind: want text, got int")

	// Each column's messages go to that column: here the first column's
	// kind is wrong, the second's base_type, and so its rebuild too, and the
	// third passes.
	c2, c3 := c, c
	c2.Name, c3.Name = "y", "z"
	cols, err = Resolve([]Case{c, c2, c3}, "v9.1.0")
	require.NoError(t, err)
	tbl.Columns = append(tbl.Columns,
		&metadata.Column{Name: "col_y", BaseType: "text", ColumnType: "varchar(16)", Kind: kind.Text},
		&metadata.Column{Name: "col_z", BaseType: "varchar", ColumnType: "varchar(16)", Kind: kind.Text})
	cfg = Config{Rebuild: func(f TypeFields) string { return f.BaseType + "(16)" }}
	msgs = diffColumns("TableMetadata", cfg, "v9.1.0", tbl, cols)
	require.Len(t, msgs, 3)
	require.Len(t, msgs[0], 1)
	require.Contains(t, msgs[0][0], "column col_x")
	require.Contains(t, msgs[0][0], "kind: want text, got int")
	require.Len(t, msgs[1], 2)
	require.Contains(t, msgs[1][0], "column col_y")
	require.Contains(t, msgs[1][0], "base_type")
	require.Contains(t, msgs[1][1], "column col_y")
	require.Contains(t, msgs[1][1], `want "varchar(16)", got "text(16)"`)
	require.Empty(t, msgs[2])
}
