package headerdetect

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestModel verifies that model.json fits the code, and that every tree ends.
func TestModel(t *testing.T) {
	m, err := Default()
	require.NoError(t, err)
	require.Equal(t, 0.5, m.Threshold)
	require.Len(t, m.Trees, 100)
	require.Len(t, m.names, 1000)
	for name := range m.names {
		require.Equal(t, strings.ToLower(name), name)
	}

	for i, tree := range m.Trees {
		require.NotEmpty(t, tree)
		for j, n := range tree {
			if n.Left == 0 {
				require.Zero(t, n.Right, "tree %d, node %d", i, j)
				continue
			}
			require.Greater(t, n.Left, j, "tree %d, node %d", i, j)
			require.Greater(t, n.Right, j, "tree %d, node %d", i, j)
			require.Less(t, max(n.Left, n.Right), len(tree), "tree %d, node %d", i, j)
			require.GreaterOrEqual(t, n.Feature, 0, "tree %d, node %d", i, j)
			require.Less(t, n.Feature, NumFeatures, "tree %d, node %d", i, j)
		}
	}
}

// TestScore verifies that the scores are those of the code that trained the model.
// If features changes, they no longer are, and the model has to be trained again.
func TestScore(t *testing.T) {
	testCases := []struct {
		name string
		csv  string
		ev   Evidence
		want float64
	}{
		{"names", "id,name,joined/1,Alice,2024-01-02/2,Bob,2024-02-03/3,Cara,2024-03-04", OtherKind, 0.9973864},
		{"record", "1,Alice,2024-01-02/2,Bob,2024-02-03/3,Cara,2024-03-04", SameKinds, 0.0046581},
		{"blank_name", "name,,note/Alice,12,x/Bob,7,/Cara,5,z", SameKinds, 0.8645302},
		{
			"text_names", "First Name,City,Status/Alice Smith,Paris,active/Bob Jones,Oslo,inactive/" +
				"Cara Lee,Rome,active/Dan Wu,Lima,active", AllText, 0.9833863,
		},
		{
			"text_record", "Alice Smith,Paris,active/Bob Jones,Oslo,inactive/Cara Lee,Rome,active/" +
				"Dan Wu,Lima,active/Eve Roy,Kyiv,inactive", Repeats, 0.0098093,
		},
		{
			"text_chinese", "姓名,城市,状态/王伟,北京,启用/李娜,上海,停用/张敏,广州,启用/" +
				"刘洋,深圳,启用/陈静,杭州,停用", AllText, 0.5568237,
		},
	}
	m, err := Default()
	require.NoError(t, err)
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var rows [][]string
			for line := range strings.SplitSeq(tc.csv, "/") {
				rows = append(rows, strings.Split(line, ","))
			}
			require.InDelta(t, tc.want, m.Score(rows, tc.ev), 1e-6)
		})
	}
}

// TestFeatures_OddInput verifies that there's always one number per feature, and
// that none of them is NaN, which would send each tree the same way.
func TestFeatures_OddInput(t *testing.T) {
	wide := make([]string, 3*maxColumns)
	for i := range wide {
		wide[i] = strings.Repeat("é", maxValueLen)
	}
	testCases := map[string][][]string{
		"blank":        {{""}, {""}},
		"no_cells":     {{"a"}, {}, nil},
		"wider_below":  {{"a"}, {"b", "c", "d"}},
		"invalid_utf8": {{"\xff\xfe"}, {"a\xffb"}, {strings.Repeat("a", maxValueLen-1) + "é"}},
		"long_wide":    {wide, wide, wide},
		"no_letters":   {{"--", "#"}, {"", "%"}, {"--", "#"}, {"--", "#"}},
	}
	for name, rows := range testCases {
		t.Run(name, func(t *testing.T) {
			for ev := range Evidence(numEvidence) {
				x := Features(rows, ev, map[string]bool{"a": true})
				require.Len(t, x, NumFeatures)
				for i, v := range x {
					require.False(t, math.IsNaN(float64(v)), "feature %d", i)
				}
				m, err := Default()
				require.NoError(t, err)
				m.Score(rows, ev)
			}
		})
	}
}

func TestEachNamePart(t *testing.T) {
	testCases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"42", nil},
		{"id", []string{"id"}},
		{"ID", []string{"id"}},
		{"first_name", []string{"first", "name"}},
		{"firstName2", []string{"first", "name"}},
		{"Zip Code (US)", []string{"zip", "code", "us"}},
		{"Größe", []string{"größe"}},
	}
	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			var got []string
			eachNamePart(tc.in, func(word string) { got = append(got, word) })
			require.Equal(t, tc.want, got)
		})
	}
}
