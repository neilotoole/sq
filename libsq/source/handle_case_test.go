package source_test

import (
	"cmp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// newCollection returns a collection with the given handles. Collection.Add
// allows uppercase, so the collection can be one that an older sq saved.
func newCollection(t *testing.T, handles ...string) *source.Collection {
	t.Helper()
	coll := &source.Collection{}
	for _, handle := range handles {
		require.NoError(t, coll.Add(newSource(handle)))
	}
	return coll
}

// TestCollection_ValidNewHandle covers the handle checks of sq add.
func TestCollection_ValidNewHandle(t *testing.T) {
	testCases := []struct {
		name     string
		existing []string
		handle   string
		wantErr  string
	}{
		{name: "lowercase", handle: "@prod/sales_db2"},
		{name: "uppercase", handle: "@Sales", wantErr: `new name "Sales" must be lowercase`},
		{name: "new_group", handle: "@Prod/sales", wantErr: `new name "Prod" must be lowercase`},
		{name: "existing_group", existing: []string{"@Prod/a"}, handle: "@Prod/b"},
		{
			name: "name_in_existing_group", existing: []string{"@Prod/a"},
			handle: "@Prod/B", wantErr: `new name "B" must be lowercase`,
		},
		{
			name: "new_subgroup_of_existing_group", existing: []string{"@Prod/a"},
			handle: "@Prod/Eu/b", wantErr: `new name "Eu" must be lowercase`,
		},
		{name: "reserved", handle: "@stdin", wantErr: "reserved"},
		{name: "reserved_uppercase", handle: "@STDIN", wantErr: `new name "STDIN" must be lowercase`},
		{name: "reserved_group_uppercase", handle: "@Active/x", wantErr: `new name "Active" must be lowercase`},
		{name: "existing_group_like_reserved", existing: []string{"@Active/x"}, handle: "@Active/y"},
		{
			name: "handle_exists", existing: []string{"@Actor"},
			handle: "@Actor", wantErr: "source with handle @Actor already exists",
		},
		{
			name: "handle_and_its_other_case_exist", existing: []string{"@Csv", "@csv"},
			handle: "@csv", wantErr: "source with handle @csv already exists",
		},
		{
			name: "group_exists", existing: []string{"@Dev/x"},
			handle: "@Dev", wantErr: `handle @Dev clashes with existing group "Dev"`,
		},
		{
			name: "nests_under_uppercase_handle", existing: []string{"@Actor"},
			handle: "@Actor/x", wantErr: `group "Actor" conflicts with existing handle @Actor`,
		},
		{
			name: "handle_differs_by_case", existing: []string{"@Csv"},
			handle: "@csv", wantErr: "new handle @csv differs only by case from existing handle @Csv",
		},
		{
			name: "handle_differs_by_case_from_group", existing: []string{"@Prod/eu/a"},
			handle: "@prod", wantErr: `new handle @prod differs only by case from existing group "Prod"`,
		},
		{
			name: "group_differs_by_case_from_handle", existing: []string{"@Prod"},
			handle: "@prod/eu/a", wantErr: `group "prod" differs only by case from existing handle @Prod`,
		},
		{
			name: "existing_group_differs_by_case_from_handle", existing: []string{"@Prod", "@prod/a"},
			handle: "@prod/b",
		},
		{
			name:     "new_subgroup_of_existing_group_differs_by_case_from_handle",
			existing: []string{"@prod/Eu", "@prod/a"},
			handle:   "@prod/eu/a", wantErr: `group "prod/eu" differs only by case from existing handle @prod/Eu`,
		},
		{name: "groups_differ_by_case", existing: []string{"@Prod/a"}, handle: "@prod/b"},
		{
			name: "same_name_in_groups_that_differ_by_case", existing: []string{"@Prod/a"},
			handle: "@prod/a", wantErr: "differs only by case from existing handle @Prod/a",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := newCollection(t, tc.existing...).ValidNewHandle(tc.handle)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestCollection_Add_reservedHandleIgnoresCase verifies that sq can add its own
// @stdin source for piped input if the config already has @STDIN.
func TestCollection_Add_reservedHandleIgnoresCase(t *testing.T) {
	require.NoError(t, newCollection(t, "@STDIN").Add(newSource(source.StdinHandle)))
}

// TestCollection_Rename_case covers the case checks of sq mv: a new name must
// be lowercase, but a name that already exists can move with its source.
func TestCollection_Rename_case(t *testing.T) {
	renameSource := func(from, to string) func(*source.Collection) error {
		return func(coll *source.Collection) error {
			_, err := coll.RenameSource(from, to)
			return err
		}
	}
	moveToGroup := func(handle, group string) func(*source.Collection) error {
		return func(coll *source.Collection) error {
			_, err := coll.MoveHandleToGroup(handle, group)
			return err
		}
	}
	renameGroup := func(from, to string) func(*source.Collection) error {
		return func(coll *source.Collection) error {
			_, err := coll.RenameGroup(from, to)
			return err
		}
	}

	testCases := []struct {
		name     string
		existing []string
		rename   func(*source.Collection) error
		want     []string
		wantErr  string
	}{
		{
			name: "source_to_lowercase", existing: []string{"@MyData"},
			rename: renameSource("@MyData", "@mydata"), want: []string{"@mydata"},
		},
		{
			name: "source_to_uppercase", existing: []string{"@x"},
			rename: renameSource("@x", "@Foo"), wantErr: `new name "Foo" must be lowercase`,
		},
		{
			name: "source_to_other_uppercase", existing: []string{"@MyData"},
			rename: renameSource("@MyData", "@MYDATA"), wantErr: `new name "MYDATA" must be lowercase`,
		},
		{
			name: "source_keeps_name_in_new_group", existing: []string{"@MyData"},
			rename: renameSource("@MyData", "@prod/MyData"), want: []string{"@prod/MyData"},
		},
		{
			name: "source_to_group_keeps_name", existing: []string{"@MyData"},
			rename: moveToGroup("@MyData", "prod"), want: []string{"@prod/MyData"},
		},
		{
			name: "source_to_root_keeps_name", existing: []string{"@Dev/MyData"},
			rename: moveToGroup("@Dev/MyData", "/"), want: []string{"@MyData"},
		},
		{
			name: "source_to_new_uppercase_group", existing: []string{"@x"},
			rename: moveToGroup("@x", "Prod"), wantErr: `new name "Prod" must be lowercase`,
		},
		{
			name: "source_to_existing_uppercase_group", existing: []string{"@x", "@Prod/a"},
			rename: moveToGroup("@x", "Prod"), want: []string{"@Prod/x", "@Prod/a"},
		},
		{
			name: "source_from_group_to_its_lowercase_form", existing: []string{"@Prod/a", "@Prod/b"},
			rename: renameSource("@Prod/a", "@prod/a"), want: []string{"@prod/a", "@Prod/b"},
		},
		{
			name: "source_differs_by_case_from_other", existing: []string{"@Csv", "@x"},
			rename: renameSource("@x", "@csv"), wantErr: "differs only by case from existing handle @Csv",
		},
		{
			name: "one_of_two_that_differ_by_case", existing: []string{"@Csv", "@csv"},
			rename: renameSource("@Csv", "@csv2"), want: []string{"@csv2", "@csv"},
		},
		{
			name: "source_to_existing_handle", existing: []string{"@Actor", "@x"},
			rename: renameSource("@x", "@Actor"), wantErr: "new handle @Actor already exists",
		},
		{
			name: "source_takes_name_of_its_uppercase_group", existing: []string{"@Dev/x"},
			rename: renameSource("@Dev/x", "@Dev"), wantErr: `new name "Dev" must be lowercase`,
		},
		{
			name: "source_name_is_same_as_its_uppercase_group", existing: []string{"@Dev/Dev"},
			rename: moveToGroup("@Dev/Dev", "/"), want: []string{"@Dev"},
		},
		{
			name: "source_from_nested_group_to_new_uppercase_group", existing: []string{"@Prod/Eu/a", "@Prod/Eu/b"},
			rename: renameSource("@Prod/Eu/a", "@prod/Eu/a"), wantErr: `new name "Eu" must be lowercase`,
		},
		{
			name: "source_in_group_like_reserved", existing: []string{"@Active/x"},
			rename: renameSource("@Active/x", "@Active/y"), want: []string{"@Active/y"},
		},
		{
			name: "source_in_existing_group_that_differs_by_case_from_handle", existing: []string{"@Prod", "@prod/a"},
			rename: renameSource("@prod/a", "@prod/b"), want: []string{"@Prod", "@prod/b"},
		},
		{
			name: "source_to_new_group_that_differs_by_case_from_handle", existing: []string{"@Prod", "@a"},
			rename:  moveToGroup("@a", "prod"),
			wantErr: `group "prod" differs only by case from existing handle @Prod`,
		},
		{
			name: "group_to_itself", existing: []string{"@Prod/a", "@prod/a", "@Prod/b"},
			rename: renameGroup("prod", "prod"), want: []string{"@Prod/a", "@prod/a", "@Prod/b"},
		},
		{
			name: "group_like_reserved_to_subgroup", existing: []string{"@In/a", "@In/b"},
			rename: renameGroup("In", "In/sub"), want: []string{"@In/sub/a", "@In/sub/b"},
		},
		{
			name: "group_to_lowercase", existing: []string{"@Dev/a", "@Dev/Sub/B"},
			rename: renameGroup("Dev", "dev"), want: []string{"@dev/a", "@dev/Sub/B"},
		},
		{
			name: "group_to_uppercase", existing: []string{"@dev/a"},
			rename: renameGroup("dev", "Dev"), wantErr: `invalid group "Dev": new name "Dev" must be lowercase`,
		},
		{
			name: "group_keeps_name_in_new_group", existing: []string{"@Dev/a"},
			rename: renameGroup("Dev", "old/Dev"), want: []string{"@old/Dev/a"},
		},
		{
			name: "group_to_root_keeps_names", existing: []string{"@Dev/Sub/B"},
			rename: renameGroup("Dev", "/"), want: []string{"@Sub/B"},
		},
		{
			name: "group_member_differs_by_case_from_other", existing: []string{"@Dev/Csv", "@prod/csv"},
			rename: renameGroup("Dev", "prod"), wantErr: "differs only by case from existing handle @prod/csv",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			coll := newCollection(t, tc.existing...)
			err := tc.rename(coll)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Equal(t, tc.existing, coll.Handles(), "a failed rename changes nothing")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, coll.Handles())
		})
	}
}

// TestSuggestHandle_case verifies that a suggested name is lowercase and that
// sq add accepts the suggestion, including in an existing uppercase group.
func TestSuggestHandle_case(t *testing.T) {
	testCases := []struct {
		name     string
		existing []string
		group    string
		loc      string // default: /tmp/MyData.csv
		want     string
	}{
		{name: "lowercase", want: "@mydata"},
		{name: "handle_differs_by_case", existing: []string{"@MyData"}, want: "@mydata2"},
		{name: "group_differs_by_case", existing: []string{"@MyData/x"}, want: "@mydata2"},
		{name: "in_uppercase_group", existing: []string{"@Dev/x"}, group: "Dev", want: "@Dev/mydata"},
		{name: "reserved", loc: "/tmp/active.csv", want: "@active2"},
		{name: "reserved_uppercase", loc: "/tmp/STDIN.csv", want: "@stdin2"},
		{name: "reserved_and_taken", existing: []string{"@active2"}, loc: "/tmp/active.csv", want: "@active3"},
		{
			name: "reserved_in_group", existing: []string{"@prod/x"}, group: "prod",
			loc: "/tmp/active.csv", want: "@prod/active",
		},
		{
			name: "in_group_like_reserved", existing: []string{"@Active/x"}, group: "Active",
			want: "@Active/mydata",
		},
		{
			name: "in_existing_group_that_differs_by_case_from_handle", existing: []string{"@Prod", "@prod/a"},
			group: "prod", want: "@prod/mydata",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			coll := newCollection(t, tc.existing...)
			require.NoError(t, coll.SetActiveGroup(tc.group))

			got, err := source.SuggestHandle(coll, drivertype.None, cmp.Or(tc.loc, "/tmp/MyData.csv"))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.NoError(t, coll.ValidNewHandle(got))
		})
	}
}

// TestSuggestHandle_reservedActiveGroup verifies that SuggestHandle returns if
// the active group is reserved, so that no name in it can be used.
func TestSuggestHandle_reservedActiveGroup(t *testing.T) {
	coll := newCollection(t, "@active/x")
	require.NoError(t, coll.SetActiveGroup("active"))

	got, err := source.SuggestHandle(coll, drivertype.None, "/tmp/actor.csv")
	require.NoError(t, err)
	require.Equal(t, "@active/actor", got)
	require.ErrorContains(t, coll.ValidNewHandle(got), "reserved")
}
