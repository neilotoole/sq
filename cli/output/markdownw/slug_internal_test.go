package markdownw

import "testing"

// TestGitHubSlug pins the GitHub-style rule: Unicode letters, marks,
// numbers, and connector punctuation (including "_") survive, spaces
// become hyphens, everything else is dropped, case folds (gh1702).
func TestGitHubSlug(t *testing.T) {
	testCases := []struct {
		name string
		want string
	}{
		{"Users", "users"},
		{"Café", "café"},
		{"日本", "日本"},
		{"Tables & views", "tables--views"},
		{"snake_case-1", "snake_case-1"},
		{"a b  c", "a-b--c"},
		{"x <img src=x> y  z", "x-img-srcx-y--z"},
		{"Élève", "élève"},
		{"naïve", "naïve"},
		{"a.b,c/d", "abcd"},
		{"ＡＢＣ123", "ａｂｃ123"},
	}
	for _, tc := range testCases {
		if got := githubSlug(tc.name); got != tc.want {
			t.Errorf("githubSlug(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestAnchorTrackerDocumentOrder pins duplicate numbering across the
// headings sq writes, in document order (gh1702).
func TestAnchorTrackerDocumentOrder(t *testing.T) {
	tr := newAnchorTracker()
	steps := []struct {
		heading string
		want    string
	}{
		{"@test", "test"},
		{"Entity Relationship Diagram", "entity-relationship-diagram"},
		{"Tables", "tables"},
		{"tables", "tables-1"},
		{"Users", "users"},
		{"users", "users-1"},
		{"users-1", "users-1-1"},
		{"Entity Relationship Diagram", "entity-relationship-diagram-1"},
		{"Café", "café"},
		{"日本", "日本"},
	}
	for _, st := range steps {
		if got := tr.next(st.heading); got != st.want {
			t.Errorf("next(%q) = %q, want %q", st.heading, got, st.want)
		}
	}
}
