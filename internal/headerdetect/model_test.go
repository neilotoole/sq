package headerdetect

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestModel verifies that model.json fits the code. ParseModel checks the trees.
func TestModel(t *testing.T) {
	m, err := Default()
	require.NoError(t, err)
	require.Equal(t, 0.5, m.Threshold)
	require.Len(t, m.Trees, 400)
	require.Len(t, m.names, 1000)
	for name := range m.names {
		require.Equal(t, strings.ToLower(name), name)
	}
}

func TestParseModel_Invalid(t *testing.T) {
	testCases := map[string]string{
		"not_json":       `{`,
		"other_file":     `{"settings":{"trees":{}}}`,
		"no_trees":       `{"threshold":0.5}`,
		"no_threshold":   `{"trees":[[{"v":1}]]}`,
		"no_nodes":       `{"threshold":0.5,"trees":[[]]}`,
		"loop":           `{"threshold":0.5,"trees":[[{"l":1,"r":2},{"l":1,"r":2},{"v":1}]]}`,
		"one_child":      `{"threshold":0.5,"trees":[[{"r":1},{"v":1}]]}`,
		"no_such_node":   `{"threshold":0.5,"trees":[[{"l":1,"r":3},{"v":1},{"v":2}]]}`,
		"other_features": `{"threshold":0.5,"trees":[[{"f":47,"l":1,"r":2},{"v":1},{"v":2}]]}`,
	}
	for name, in := range testCases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseModel([]byte(in))
			require.ErrorContains(t, err, "header model")
		})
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
		{"names", "id,name,joined/1,Alice,2024-01-02/2,Bob,2024-02-03/3,Cara,2024-03-04", OtherKind, 0.9999330},
		{"record", "1,Alice,2024-01-02/2,Bob,2024-02-03/3,Cara,2024-03-04", SameKinds, 0.0010681},
		{"blank_name", "name,,note/Alice,12,x/Bob,7,/Cara,5,z", SameKinds, 0.9754472},
		{
			"text_names", "First Name,City,Status/Alice Smith,Paris,active/Bob Jones,Oslo,inactive/" +
				"Cara Lee,Rome,active/Dan Wu,Lima,active", AllText, 0.9982054,
		},
		{
			"text_record", "Alice Smith,Paris,active/Bob Jones,Oslo,inactive/Cara Lee,Rome,active/" +
				"Dan Wu,Lima,active/Eve Roy,Kyiv,inactive", Repeats, 0.0013687,
		},
		{
			"text_chinese", "姓名,城市,状态/王伟,北京,启用/李娜,上海,停用/张敏,广州,启用/" +
				"刘洋,深圳,启用/陈静,杭州,停用", AllText, 0.5060256,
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

// TestPickColumns_NaN verifies that NaN isn't a number here, as it isn't one for
// the rules, so columns of it don't hide a column that says more.
func TestPickColumns_NaN(t *testing.T) {
	rows := make([][]string, 3)
	for range maxColumns {
		rows[0] = append(rows[0], "text")
		rows[1] = append(rows[1], "NaN")
		rows[2] = append(rows[2], "Inf")
	}
	rows[0], rows[1], rows[2] = append(rows[0], "id"), append(rows[1], "1"), append(rows[2], "2")
	require.Contains(t, pickColumns(rows), maxColumns)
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

// TestNameFeatures verifies that more than one list of names gives the same
// numbers as each list on its own, and as Features.
func TestNameFeatures(t *testing.T) {
	rows := [][]string{{"id", "first name", "city"}, {"1", "Ann", "Oslo"}, {"2", "Bob", "Rome"}}
	a, b := map[string]bool{"id": true, "name": true}, map[string]bool{"city": true}
	got := NameFeatures(rows, []map[string]bool{a, b})
	require.Len(t, got, 2*NumNameFeatures)
	require.NotEqual(t, got[:NumNameFeatures], got[NumNameFeatures:])
	for i, names := range []map[string]bool{a, b} {
		one := got[i*NumNameFeatures : (i+1)*NumNameFeatures]
		require.Equal(t, NameFeatures(rows, []map[string]bool{names}), one)
		all := Features(rows, SameKinds, names)
		require.Equal(t, all[len(all)-NumNameFeatures:], one)
	}
}
