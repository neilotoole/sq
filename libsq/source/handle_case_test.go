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
			name: "uppercase_and_differs_by_case", existing: []string{"@csv"},
			handle: "@CSV", wantErr: `new name "CSV" must be lowercase`,
		},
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
			name: "source_moves_below_its_own_uppercase_name", existing: []string{"@MyData"},
			rename: renameSource("@MyData", "@MyData/csv"), wantErr: `new name "MyData" must be lowercase`,
		},
		{
			name: "source_below_lowercase_form_of_its_name", existing: []string{"@MyData"},
			rename: renameSource("@MyData", "@mydata/csv"), want: []string{"@mydata/csv"},
		},
		{
			name: "source_to_lowercase_form_of_its_group", existing: []string{"@MyData/csv"},
			rename: renameSource("@MyData/csv", "@mydata"), want: []string{"@mydata"},
		},
		{
			// The old handle wasn't below @Prod, so this is a new conflict.
			name: "source_name_begins_with_other_name", existing: []string{"@PRODuction", "@Prod"},
			rename:  renameSource("@PRODuction", "@prod/x"),
			wantErr: `group "prod" differs only by case from existing handle @Prod`,
		},
		{
			name: "group_to_existing_uppercase_group", existing: []string{"@dev/x", "@Prod/a"},
			rename: renameGroup("dev", "Prod"), want: []string{"@Prod/x", "@Prod/a"},
		},
		// These configs already have a conflict, which the rename doesn't add to.
		{
			name: "source_with_case_conflict_to_lowercase", existing: []string{"@Csv", "@CSV"},
			rename: renameSource("@Csv", "@csv"), want: []string{"@csv", "@CSV"},
		},
		{
			name: "source_with_case_conflict_with_group_to_lowercase", existing: []string{"@Prod", "@PROD/x"},
			rename: renameSource("@Prod", "@prod"), want: []string{"@prod", "@PROD/x"},
		},
		{
			name: "group_with_case_conflict_with_source_to_lowercase", existing: []string{"@Prod", "@PROD/x"},
			rename: renameGroup("PROD", "prod"), want: []string{"@Prod", "@prod/x"},
		},
		{
			name: "source_from_group_with_case_conflict", existing: []string{"@Prod", "@PROD/x", "@PROD/y"},
			rename: renameSource("@PROD/x", "@prod/x"), want: []string{"@Prod", "@prod/x", "@PROD/y"},
		},
		{
			name: "group_to_its_subgroup_with_case_conflict", existing: []string{"@A/B", "@a/b/x", "@a/y"},
			rename: renameGroup("a", "a/b"), want: []string{"@A/B", "@a/b/b/x", "@a/b/y"},
		},
		{
			name: "merge_groups_with_case_conflict", existing: []string{"@Dev/Csv", "@dev/csv"},
			rename: renameGroup("Dev", "dev"), want: []string{"@dev/Csv", "@dev/csv"},
		},
		// Another source's conflict doesn't excuse a new one.
		{
			name: "group_member_adds_case_conflict", existing: []string{"@Dev/a", "@Dev/Csv", "@prod/A"},
			rename: renameGroup("Dev", "prod"), wantErr: "new handle @prod/a differs only by case from existing handle @prod/A",
		},
		{
			name: "source_with_case_conflict_adds_another", existing: []string{"@Csv", "@CSV", "@Tsv"},
			rename: renameSource("@Csv", "@tsv"), wantErr: "differs only by case from existing handle @Tsv",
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
		{
			name: "taken_in_uppercase_group", existing: []string{"@Dev/x", "@Dev/mydata"}, group: "Dev",
			want: "@Dev/mydata2",
		},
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

// TestCollection_activeGroupRemoved verifies that the active group is reset when
// its last source is moved out or removed, including one in a subgroup.
func TestCollection_activeGroupRemoved(t *testing.T) {
	testCases := []struct {
		name     string
		existing []string
		active   string
		do       func(*source.Collection) error
		want     string
	}{
		{
			name: "remove_only_source", existing: []string{"@Dev/x"}, active: "Dev",
			do: func(coll *source.Collection) error { return coll.Remove("@Dev/x") }, want: "/",
		},
		{
			name: "remove_group", existing: []string{"@dev/sub/x", "@y"}, active: "dev",
			do: func(coll *source.Collection) error {
				_, err := coll.RemoveGroup("dev/sub")
				return err
			},
			want: "/",
		},
		{
			name: "rename_source_in_subgroup", existing: []string{"@dev/sub/x"}, active: "dev",
			do: func(coll *source.Collection) error {
				_, err := coll.RenameSource("@dev/sub/x", "@x")
				return err
			},
			want: "/",
		},
		{
			name: "move_source_in_subgroup", existing: []string{"@dev/sub/x"}, active: "dev",
			do: func(coll *source.Collection) error {
				_, err := coll.MoveHandleToGroup("@dev/sub/x", "prod")
				return err
			},
			want: "prod",
		},
		{
			name: "rename_subgroup_to_root", existing: []string{"@dev/sub/x"}, active: "dev",
			do: func(coll *source.Collection) error {
				_, err := coll.RenameGroup("dev/sub", "/")
				return err
			},
			want: "/",
		},
		{
			name: "rename_subgroup", existing: []string{"@dev/sub/x"}, active: "dev",
			do: func(coll *source.Collection) error {
				_, err := coll.RenameGroup("dev/sub", "prod")
				return err
			},
			want: "prod",
		},
		{
			name: "active_group_still_exists", existing: []string{"@dev/sub/x", "@dev/y"}, active: "dev",
			do: func(coll *source.Collection) error {
				_, err := coll.RenameGroup("dev/sub", "prod")
				return err
			},
			want: "dev",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			coll := newCollection(t, tc.existing...)
			require.NoError(t, coll.SetActiveGroup(tc.active))
			require.NoError(t, tc.do(coll))
			require.Equal(t, tc.want, coll.ActiveGroup())
			require.True(t, coll.IsExistingGroup(coll.ActiveGroup()))
		})
	}
}

// TestSuggestHandle_missingActiveGroup verifies that a config whose active group
// doesn't exist, which an older sq could save, gets a handle in the root group.
func TestSuggestHandle_missingActiveGroup(t *testing.T) {
	for _, group := range []string{"Dev", "dev", "active"} {
		t.Run(group, func(t *testing.T) {
			coll := &source.Collection{}
			require.NoError(t, coll.UnmarshalJSON([]byte(`{"active.group":"`+group+`","sources":[]}`)))
			require.Equal(t, group, coll.ActiveGroup())

			got, err := source.SuggestHandle(coll, drivertype.None, "/tmp/actor.csv")
			require.NoError(t, err)
			require.Equal(t, "@actor", got)
			require.NoError(t, coll.ValidNewHandle(got))
		})
	}
}

// TestCollection_missingActiveGroup verifies that adding, renaming or removing a
// source resets the active group if it doesn't exist, which an older sq could
// cause, and that the active group is kept if the source is added to it.
func TestCollection_missingActiveGroup(t *testing.T) {
	testCases := []struct {
		name string
		do   func(*source.Collection) error
		want string
	}{
		{
			name: "add",
			do:   func(coll *source.Collection) error { return coll.Add(newSource("@z")) }, want: "/",
		},
		{
			name: "add_to_missing_group",
			do:   func(coll *source.Collection) error { return coll.Add(newSource("@dev/z")) }, want: "dev",
		},
		{
			name: "rename_source",
			do: func(coll *source.Collection) error {
				_, err := coll.RenameSource("@prod/x", "@staging/x")
				return err
			},
			want: "/",
		},
		{
			name: "rename_group",
			do: func(coll *source.Collection) error {
				_, err := coll.RenameGroup("prod", "staging")
				return err
			},
			want: "/",
		},
		{
			name: "rename_source_to_itself",
			do: func(coll *source.Collection) error {
				_, err := coll.RenameSource("@y", "@y")
				return err
			},
			want: "/",
		},
		{
			name: "rename_group_to_itself",
			do: func(coll *source.Collection) error {
				_, err := coll.RenameGroup("prod", "prod")
				return err
			},
			want: "/",
		},
		{
			name: "remove", want: "/",
			do: func(coll *source.Collection) error { return coll.Remove("@y") },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			coll := &source.Collection{}
			require.NoError(t, coll.UnmarshalJSON([]byte(`{"active.group":"dev","sources":[
{"handle":"@prod/x","driver":"csv","location":"/tmp/x.csv"},
{"handle":"@y","driver":"csv","location":"/tmp/y.csv"}]}`)))
			require.Equal(t, "dev", coll.ActiveGroup())

			require.NoError(t, tc.do(coll))
			require.Equal(t, tc.want, coll.ActiveGroup())
		})
	}
}

// TestCollection_RenameGroup_missingActiveSubgroup verifies that renaming a group
// doesn't turn a missing active group below it into another group that exists.
func TestCollection_RenameGroup_missingActiveSubgroup(t *testing.T) {
	coll := &source.Collection{}
	require.NoError(t, coll.UnmarshalJSON([]byte(`{"active.group":"prod/gone","sources":[
{"handle":"@prod/a","driver":"csv","location":"/tmp/a.csv"},
{"handle":"@dest/gone/b","driver":"csv","location":"/tmp/b.csv"}]}`)))

	_, err := coll.RenameGroup("prod", "dest")
	require.NoError(t, err)
	require.Equal(t, "/", coll.ActiveGroup())
}

// TestCollection_Rename_exactOverlap verifies that a source and a group with
// exactly the same name, which a very old sq could save, can't be renamed to
// differ only by case. On a case-insensitive filesystem, clearing the source's
// cache would then clear the group's too.
func TestCollection_Rename_exactOverlap(t *testing.T) {
	newColl := func() *source.Collection {
		coll := &source.Collection{}
		require.NoError(t, coll.UnmarshalJSON([]byte(`{"sources":[
{"handle":"@Prod","driver":"csv","location":"/tmp/x.csv"},
{"handle":"@Prod/x","driver":"csv","location":"/tmp/y.csv"}]}`)))
		return coll
	}

	_, err := newColl().RenameSource("@Prod", "@prod")
	require.ErrorContains(t, err, `new handle @prod differs only by case from existing group "Prod"`)

	_, err = newColl().RenameSource("@Prod/x", "@prod/x")
	require.ErrorContains(t, err, `group "prod" differs only by case from existing handle @Prod`)

	_, err = newColl().RenameGroup("Prod", "prod")
	require.ErrorContains(t, err, `group "prod" differs only by case from existing handle @Prod`)

	_, err = newColl().RenameGroup("Prod", "Prod")
	require.NoError(t, err, "no-op")

	coll := newColl()
	_, err = coll.RenameSource("@Prod", "@prod2")
	require.NoError(t, err)
	_, err = coll.RenameGroup("Prod", "prod")
	require.NoError(t, err)
	require.Equal(t, []string{"@prod2", "@prod/x"}, coll.Handles())
}

// TestCollection_RenameSource_activeAlias verifies that "@active" is resolved to
// the source's handle, so that the source stays active.
func TestCollection_RenameSource_activeAlias(t *testing.T) {
	coll := newCollection(t, "@Csv", "@CSV")
	_, err := coll.SetActive("@Csv", false)
	require.NoError(t, err)

	_, err = coll.RenameSource(source.ActiveHandle, "@csv")
	require.NoError(t, err)
	require.Equal(t, []string{"@csv", "@CSV"}, coll.Handles())
	require.Equal(t, "@csv", coll.ActiveHandle())
}
