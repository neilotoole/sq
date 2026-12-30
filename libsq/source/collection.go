package source

import (
	"cmp"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/samber/lo"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source/location"
)

const (
	msgUnknownSrc  = "unknown source %s"
	msgNoActiveSrc = "no active source"

	// RootGroup is the identifier for the default root group.
	RootGroup = "/"
)

// Collection is a set of sources. Typically it is loaded from config
// at a start of a run. Collection's methods are safe for concurrent use.
//
// A Collection holds a mutex, so don't copy one: use [Collection.Clone]. It
// can't be encoded directly: encode the result of [Collection.Record].
type Collection struct {
	// data holds the set's data.
	data collData

	// mu is the mutex used by exported methods. A method
	// should never call an exported method. Many exported methods
	// have an internal equivalent, e.g. "IsExistingGroup" and
	// "isExistingGroup", which should be used instead.
	mu sync.Mutex
}

// collData holds the data of a [Collection]. Its fields are those of
// [CollectionRecord], with the sources as *Source.
type collData struct {
	ActiveSrc   string
	ActiveGroup string
	Sources     []*Source
}

// Record returns c as a [CollectionRecord], which can be encoded, writing each
// location with text. The record is a point-in-time snapshot: changing it doesn't
// change c. It returns nil if c is nil.
func (c *Collection) Record(text func(location.Loc) string) *CollectionRecord {
	if c == nil {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	return &CollectionRecord{
		ActiveSrc:   c.data.ActiveSrc,
		ActiveGroup: c.data.ActiveGroup,
		Sources:     sourceRecords(c.data.Sources, text),
	}
}

// decode sets c's data from a [CollectionRecord] that unmarshal fills. As with
// encoding/json, what the input doesn't have stays as it is, and a null is the
// same as nothing. An error leaves c unchanged.
//
// It drops any nil source entries (a config whose sources list contains a null
// element decodes to a nil *Record). This keeps the collection's no-nil-entry
// invariant so readers don't have to.
func (c *Collection) decode(unmarshal func(any) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	rec := &CollectionRecord{ActiveSrc: c.data.ActiveSrc, ActiveGroup: c.data.ActiveGroup}
	if err := unmarshal(rec); err != nil {
		return err
	}

	c.data.ActiveSrc, c.data.ActiveGroup = rec.ActiveSrc, rec.ActiveGroup
	if rec.Sources != nil || c.data.Sources == nil {
		c.data.Sources = lo.Compact(lo.Map(rec.Sources, func(r *Record, _ int) *Source {
			return r.Source()
		}))
	}
	return nil
}

// MarshalJSON implements json.Marshaler. It always returns an error: encode the
// result of [Collection.Record] instead, which chooses how locations are written.
func (c *Collection) MarshalJSON() ([]byte, error) {
	return nil, errz.New("source: a Collection is encoded through its Record")
}

// UnmarshalJSON implements json.Unmarshaler.
func (c *Collection) UnmarshalJSON(b []byte) error {
	return c.decode(func(v any) error { return json.Unmarshal(b, v) })
}

// MarshalYAML implements yaml.Marshaler. It always returns an error: encode the
// result of [Collection.Record] instead, which chooses how locations are written.
func (c *Collection) MarshalYAML() (any, error) {
	return nil, errz.New("source: a Collection is encoded through its Record")
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (c *Collection) UnmarshalYAML(unmarshal func(any) error) error {
	return c.decode(unmarshal)
}

// Sources returns a new slice containing the set's sources.
// It is safe to mutate the returned slice, but note that
// changes to the *Source elements themselves do take effect
// in the set's backing data.
func (c *Collection) Sources() []*Source {
	c.mu.Lock()
	defer c.mu.Unlock()

	srcs := make([]*Source, len(c.data.Sources))
	copy(srcs, c.data.Sources)

	return srcs
}

// Visit visits each source.
func (c *Collection) Visit(fn func(src *Source) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	for i := range c.data.Sources {
		if c.data.Sources[i] == nil {
			continue
		}
		if err := fn(c.data.Sources[i]); err != nil {
			return err
		}
	}

	return nil
}

// String returns a log/debug friendly representation.
func (c *Collection) String() string {
	return stringz.SprintJSON(c.Record(location.Loc.String))
}

// Add adds src to c. If the active group doesn't exist, even with src added, it's
// reset to the root group: an older sq could leave it set to a group that was
// removed.
func (c *Collection) Add(src *Source) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if src == nil {
		return errz.New("cannot add nil source")
	}

	if err := ValidHandle(src.Handle); err != nil {
		return err
	}

	if err := c.requireCanAdd(src.Handle); err != nil {
		return err
	}

	c.data.Sources = append(c.data.Sources, src)
	return c.replaceMissingActiveGroup(false, RootGroup)
}

// replaceMissingActiveGroup changes the active group if it doesn't exist. If it
// existed before the current operation, which is what arg existed says, the
// operation moved its last source, and dest becomes the active group. Otherwise,
// it's reset to the root group.
func (c *Collection) replaceMissingActiveGroup(existed bool, dest string) error {
	if c.isExistingGroup(c.activeGroup()) {
		return nil
	}
	if !existed {
		dest = RootGroup
	}
	return c.setActiveGroup(dest)
}

// requireCanAdd returns an error if a source with the given handle can't be
// added to c, because of an existing handle or group. It's case-sensitive: see
// caseChecker.
func (c *Collection) requireCanAdd(handle string) error {
	if c.isExistingHandle(handle) {
		return errz.Errorf("conflict: source with handle %s already exists", handle)
	}

	if err := c.requireNoAncestorHandle(groupFromHandle(handle)); err != nil {
		return err
	}

	if c.isExistingGroup(handle[1:]) {
		return errz.Errorf("conflict: handle %s clashes with existing group %q",
			handle, handle[1:])
	}
	return nil
}

// requireNoAncestorHandle returns an error if group, or any ancestor of
// group, is the name of an existing handle. For group "prod/db" it checks
// handles @prod and @prod/db. This prevents a source (or group) from
// nesting below an existing handle: handles and groups share path
// semantics (e.g. the cache dir layout maps handle path segments to
// directories), so e.g. @prod and @prod/db/x must not coexist. The
// reverse direction (a new handle clashing with an existing group) is
// enforced via isExistingGroup, whose groups() expansion is transitive.
func (c *Collection) requireNoAncestorHandle(group string) error {
	if group == "" || group == "/" {
		return nil
	}

	parts := strings.Split(group, "/")
	for i := range parts {
		ancestor := "@" + strings.Join(parts[:i+1], "/")
		if c.isExistingHandle(ancestor) {
			return errz.Errorf("conflict: group %q conflicts with existing handle %s",
				group, ancestor)
		}
	}
	return nil
}

// ValidNewHandle checks whether a user can add a source with the given handle:
// it must be a valid handle that isn't reserved, it can't conflict with an
// existing handle or group, even if they differ by case, and any new name in it
// must be lowercase.
//
// The case checks aren't in Add, because sq also uses Add for its own handles,
// such as @stdin, and an existing config can have @STDIN.
func (c *Collection) ValidNewHandle(handle string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := ValidNewHandle(handle); err != nil {
		return err
	}
	// An exact conflict comes first: if @Actor exists, the problem with adding
	// it again isn't that it's uppercase.
	if err := c.requireCanAdd(handle); err != nil {
		return err
	}
	if err := c.requireLowercase(handle, ""); err != nil {
		return err
	}
	return c.newCaseChecker().check("", handle)
}

// requireLowercase returns an error if ref, a new handle or group, has a name
// with an uppercase letter. New names must be lowercase, but sq used to allow
// uppercase, and names that already exist can still be used. So these are
// allowed:
//
//   - A group that already exists, as in @Dev/new if there's a group Dev. A
//     source can't take the group's name, though: @Dev is a new name for it.
//   - The last name in ref, if it's keep. For a rename, keep is the last name
//     in the old handle or group, which moves to a new group: @MyData can
//     become @prod/MyData.
func (c *Collection) requireLowercase(ref, keep string) error {
	refPath, isHandle := strings.CutPrefix(ref, "@")
	kind := "group"
	if isHandle {
		kind = "handle"
	}

	names := strings.Split(refPath, "/")
	for i, name := range names {
		isLast := i == len(names)-1
		if name == strings.ToLower(name) || isLast && name == keep {
			continue
		}
		if isGroup := !isLast || !isHandle; isGroup && c.isExistingGroup(strings.Join(names[:i+1], "/")) {
			continue
		}
		return errz.Errorf("invalid %s %q: new name %q must be lowercase", kind, ref, name)
	}
	return nil
}

// caseChecker checks new handles for a conflict with an existing handle or group
// that differs only by case. On a case-insensitive filesystem, such handles share
// a cache dir, so clearing one's cache clears the other's.
//
// A conflict that the config already has isn't an error, because an older sq
// allowed them, and the user must be able to fix one name at a time. If there's
// both @Prod and @prod/a, then @prod/b doesn't add a conflict, and if there's
// both @Csv and @CSV, then @Csv can become @csv. But if there's both @Prod and
// @Prod/x, which an even older sq allowed, then @Prod can't become @prod: names
// that overlap exactly don't delete each other's cache.
//
// Groups that differ only by case are allowed: their sources have separate cache
// dirs, and it lets a user move sources from Prod to prod one at a time.
type caseChecker struct {
	// handles and groups hold the names that a new handle can conflict with,
	// without "@", keyed by the lowercase name.
	handles, groups map[string][]string

	// existingGroups are all the groups before any rename.
	existingGroups map[string]bool
}

// newCaseChecker returns a caseChecker for adding a source to c, or for renaming
// the sources in moving. Their old handles can't conflict.
func (c *Collection) newCaseChecker(moving ...*Source) *caseChecker {
	cc := &caseChecker{
		handles:        map[string][]string{},
		groups:         map[string][]string{},
		existingGroups: map[string]bool{},
	}
	for _, g := range c.groups() {
		cc.existingGroups[g] = true
	}

	others := c.without(moving...)
	for _, h := range others.handles() {
		key := strings.ToLower(h[1:])
		cc.handles[key] = append(cc.handles[key], h[1:])
	}
	for _, g := range others.groups() {
		key := strings.ToLower(g)
		cc.groups[key] = append(cc.groups[key], g)
	}
	return cc
}

// check returns an error if newHandle, or a new group that it's in, differs only
// by case from an existing handle, or if newHandle differs only by case from an
// existing group. For a rename, oldHandle is the source's old handle: if it
// already had the same conflict, that's not an error. Otherwise, it's empty.
func (cc *caseChecker) check(oldHandle, newHandle string) error {
	name, oldName := newHandle[1:], strings.TrimPrefix(oldHandle, "@")

	if h, ok := newCaseConflict(cc.handles, name, oldName); ok {
		return errz.Errorf("conflict: new handle %s differs only by case from existing handle @%s",
			newHandle, h)
	}
	if g, ok := newCaseConflict(cc.groups, name, oldName); ok {
		return errz.Errorf("conflict: new handle %s differs only by case from existing group %q",
			newHandle, g)
	}

	for g := groupFromHandle(newHandle); g != ""; g = groupFromHandle("@" + g) {
		if cc.existingGroups[g] {
			continue
		}
		// If the old handle was below g, ignoring case, get g as it was there.
		var oldG string
		if len(oldName) > len(g) && oldName[len(g)] == '/' {
			oldG = oldName[:len(g)]
		}
		if h, ok := newCaseConflict(cc.handles, g, oldG); ok {
			return errz.Errorf("conflict: group %q differs only by case from existing handle @%s", g, h)
		}
	}
	return nil
}

// newCaseConflict returns the first name in existing that differs only by case
// from name, but didn't differ only by case from oldName. Arg existing is keyed
// by the lowercase name.
func newCaseConflict(existing map[string][]string, name, oldName string) (string, bool) {
	return lo.Find(existing[strings.ToLower(name)], func(s string) bool {
		hadConflict := s != oldName && strings.EqualFold(s, oldName)
		return s != name && !hadConflict
	})
}

// lowercaseNames returns the set of c's handles (without the "@") and groups, in
// lowercase.
func (c *Collection) lowercaseNames() map[string]bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	names := map[string]bool{}
	for _, h := range c.handles() {
		names[strings.ToLower(h[1:])] = true
	}
	for _, g := range c.groups() {
		names[strings.ToLower(g)] = true
	}
	return names
}

// IsExistingSource returns true if handle already exists in the set.
func (c *Collection) IsExistingSource(handle string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isExistingHandle(handle)
}

func (c *Collection) isExistingHandle(handle string) bool {
	i, _ := c.indexOf(handle)
	return i != -1
}

func (c *Collection) indexOf(handle string) (int, *Source) {
	for i, src := range c.data.Sources {
		if src != nil && src.Handle == handle {
			return i, src
		}
	}

	return -1, nil
}

// Active returns the active source, or nil if no active source.
func (c *Collection) Active() *Source {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.active()
}

// RenameSource renames oldHandle to newHandle.
// If the source was the active source, it remains so (under
// the new handle).
// If the source was the only one in the active group, or in a
// subgroup of it, newHandle's group becomes the new active group.
func (c *Collection) RenameSource(oldHandle, newHandle string) (*Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.renameSource(oldHandle, newHandle)
}

func (c *Collection) renameSource(oldHandle, newHandle string) (*Source, error) {
	if err := ValidNewHandle(newHandle); err != nil {
		return nil, err
	}

	src, err := c.get(oldHandle)
	if err != nil {
		return nil, err
	}

	oldHandle = src.Handle // The arg can be "@active".
	if newHandle == oldHandle {
		// no-op, apart from the active group
		return src, c.replaceMissingActiveGroup(false, RootGroup)
	}

	// The rename removes oldHandle, so src itself can't conflict: check
	// newHandle against the other sources only.
	if err = c.without(src).requireNoConflict(newHandle); err != nil {
		return nil, err
	}

	if err = c.requireLowercase(newHandle, path.Base(src.Handle[1:])); err != nil {
		return nil, err
	}

	if err = c.newCaseChecker(src).check(oldHandle, newHandle); err != nil {
		return nil, err
	}

	activeGroupExisted := c.isExistingGroup(c.activeGroup())

	// Do the actual renaming of the handle.
	src.Handle = newHandle

	if c.data.ActiveSrc == oldHandle {
		if _, err = c.setActive(newHandle, false); err != nil {
			return nil, err
		}
	}

	if err = c.replaceMissingActiveGroup(activeGroupExisted, src.Group()); err != nil {
		return nil, err
	}

	return src, nil
}

// without returns a new collection that has c's sources, except srcs. It's for
// checking a rename of srcs for conflicts: the rename removes their old
// handles, so those can't conflict.
func (c *Collection) without(srcs ...*Source) *Collection {
	others := &Collection{}
	others.data.Sources = lo.Without(c.data.Sources, srcs...)
	return others
}

// requireNoConflict returns an error if a source with handle newHandle can't
// be in c, because of an existing handle or group. It's case-sensitive: see
// caseChecker.
func (c *Collection) requireNoConflict(newHandle string) error {
	if c.isExistingHandle(newHandle) {
		return errz.Errorf("conflict: new handle %s already exists", newHandle)
	}

	if c.isExistingGroup(newHandle[1:]) {
		return errz.Errorf("conflict: new handle %s conflicts with existing group %q",
			newHandle, newHandle[1:])
	}

	return c.requireNoAncestorHandle(groupFromHandle(newHandle))
}

// RenameGroup renames oldGroup to newGroup. Each affected source
// is returned. This effectively "moves" sources in oldGroup to newGroup,
// by renaming those sources. If the active source is one of them, it
// remains active. If the active group is oldGroup or below it, the active
// group is renamed too. If oldGroup had the only sources in the active group,
// newGroup becomes the active group. If an error is returned, c is unchanged.
//
// Any new name in newGroup must be lowercase. The names below oldGroup stay as
// they are.
func (c *Collection) RenameGroup(oldGroup, newGroup string) ([]*Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if oldGroup == "/" || oldGroup == "" {
		return nil, errz.New("cannot rename root group")
	}

	if err := ValidGroup(oldGroup); err != nil {
		return nil, err
	}
	if err := ValidGroup(newGroup); err != nil {
		return nil, err
	}

	if err := c.requireGroupExists(oldGroup); err != nil {
		return nil, err
	}

	srcs, err := c.sourcesInGroup(oldGroup, false)
	if err != nil {
		return nil, err
	}

	if newGroup == oldGroup {
		// no-op, apart from the active group
		return srcs, c.replaceMissingActiveGroup(false, RootGroup)
	}

	// The sources move together, so they can't conflict with each other's old
	// handles: check against the sources outside oldGroup only. Check all of
	// them before renaming any.
	others := c.without(srcs...)
	if err = others.requireNoAncestorHandle(newGroup); err != nil {
		return nil, err
	}

	// Each path below oldGroup, whether of a source or a group, begins with
	// oldPrefix, and only that prefix changes.
	oldPrefix, newPrefix := oldGroup+"/", newGroup+"/"
	if newGroup == "/" || newGroup == "" {
		newPrefix = ""
	}

	newHandles := make([]string, len(srcs))
	for i, src := range srcs {
		newHandles[i] = "@" + newPrefix + strings.TrimPrefix(src.Handle[1:], oldPrefix)
		if err = ValidNewHandle(newHandles[i]); err != nil {
			return nil, err
		}
		if err = others.requireNoConflict(newHandles[i]); err != nil {
			return nil, err
		}
	}

	if err = c.requireLowercase(newGroup, path.Base(oldGroup)); err != nil {
		return nil, err
	}

	cc := c.newCaseChecker(srcs...)
	for i, src := range srcs {
		if err = cc.check(src.Handle, newHandles[i]); err != nil {
			return nil, err
		}
	}

	activeSrc := c.active()
	activeGroupExisted := c.isExistingGroup(c.activeGroup())
	for i, src := range srcs {
		src.Handle = newHandles[i]
	}
	if activeSrc != nil {
		c.data.ActiveSrc = activeSrc.Handle
	}

	// If the active group didn't exist, don't rename it: there could be an
	// unrelated group with the new name.
	if subgroup, ok := strings.CutPrefix(c.activeGroup()+"/", oldPrefix); ok && activeGroupExisted {
		c.data.ActiveGroup = strings.TrimSuffix(newPrefix+subgroup, "/")
		if c.data.ActiveGroup == "" {
			c.data.ActiveGroup = "/"
		}
	}

	if err = c.replaceMissingActiveGroup(activeGroupExisted, newGroup); err != nil {
		return nil, err
	}

	return srcs, nil
}

// MoveHandleToGroup moves renames handle to be in toGroup.
//
//	$ sq mv @prod/db production
//	@production/db
//
//	$ sq mv @prod/db /
//	@db
func (c *Collection) MoveHandleToGroup(handle, toGroup string) (*Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	src, err := c.get(handle)
	if err != nil {
		return nil, err
	}

	if err := ValidGroup(toGroup); err != nil {
		return nil, err
	}

	var newHandle string
	oldGroup := src.Group()

	// oldGroup is always the handle's group segment (right after "@"),
	// so replacing its first occurrence rewrites only that segment. For
	// a root source (oldGroup == "") the "/"-anchored replaces are no-ops
	// on a handle that has no "/", which is the intended behavior.
	switch {
	case toGroup == "/":
		newHandle = strings.Replace(handle, oldGroup+"/", "", 1)
	case oldGroup == "":
		newHandle = "@" + toGroup + "/" + handle[1:]
	default:
		newHandle = strings.Replace(handle, oldGroup, toGroup, 1)
	}

	return c.renameSource(handle, newHandle)
}

// ActiveHandle returns the handle of the active source,
// or empty string if no active src.
func (c *Collection) ActiveHandle() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	src := c.active()
	if src == nil {
		return ""
	}

	return src.Handle
}

func (c *Collection) active() *Source {
	if c.data.ActiveSrc == "" {
		return nil
	}

	i, src := c.indexOf(c.data.ActiveSrc)
	if i == -1 {
		return nil
	}

	return src
}

// Get gets the src with handle, or returns an error.
func (c *Collection) Get(handle string) (*Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.get(handle)
}

// Get gets the src with handle, or returns an error.
func (c *Collection) get(handle string) (*Source, error) {
	handle = strings.TrimSpace(handle)
	if handle == "" {
		return nil, errz.Errorf(msgUnknownSrc, RedactArg(handle))
	}

	if !strings.HasPrefix(handle, "@") {
		handle = "@" + handle
	}

	// Special handling for "@active", which is the reserved
	// handle for the active source.
	if handle == ActiveHandle {
		activeSrc := c.active()
		if activeSrc == nil {
			return nil, errz.New(msgNoActiveSrc)
		}
		return activeSrc, nil
	}

	i, src := c.indexOf(handle)
	if i == -1 {
		return nil, errz.Errorf(msgUnknownSrc, RedactArg(handle))
	}

	return src, nil
}

// SetActive sets the active src, or unsets any active
// src if handle is empty (and thus returns nil,nil).
// If handle does not exist, an error is returned, unless
// arg force is true. In which case, the returned *Source may
// be nil.
//
// TODO: Revisit SetActive(force) mechanism. It's a hack that
// we shouldn't need.
func (c *Collection) SetActive(handle string, force bool) (*Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.setActive(handle, force)
}

func (c *Collection) setActive(handle string, force bool) (*Source, error) {
	if handle == "" {
		c.data.ActiveSrc = ""
		return nil, nil //nolint:nilnil
	}

	if err := ValidHandle(handle); err != nil {
		return nil, err
	}

	if force {
		c.data.ActiveSrc = handle
		src, _ := c.get(handle)
		return src, nil
	}

	for _, src := range c.data.Sources {
		if src != nil && src.Handle == handle {
			c.data.ActiveSrc = handle
			return src, nil
		}
	}

	return nil, errz.Errorf(msgUnknownSrc, RedactArg(handle))
}

// Remove removes from the set the src having handle.
func (c *Collection) Remove(handle string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.remove(handle)
}

// RemoveGroup removes all sources that are children of group.
// The removed sources are returned. If group was the active
// group, the active group is set to "/" (root group).
func (c *Collection) RemoveGroup(group string) ([]*Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	activeGroup := c.activeGroup()

	srcs, err := c.sourcesInGroup(group, false)
	if err != nil {
		return nil, err
	}

	for i := range srcs {
		if err = c.remove(srcs[i].Handle); err != nil {
			return nil, err
		}
	}

	if err = c.requireGroupExists(activeGroup); err != nil {
		if err = c.setActiveGroup("/"); err != nil {
			return nil, err
		}
	}

	return srcs, nil
}

// remove handle from the set. By virtue of removing
// handle, the active source and active group may be reset
// to their defaults.
func (c *Collection) remove(handle string) error {
	if len(c.data.Sources) == 0 {
		return errz.Errorf(msgUnknownSrc, RedactArg(handle))
	}

	activeG := c.activeGroup()

	i, _ := c.indexOf(handle)
	if i == -1 {
		return errz.Errorf(msgUnknownSrc, RedactArg(handle))
	}

	if c.data.ActiveSrc == handle {
		c.data.ActiveSrc = ""
	}

	pre := c.data.Sources[:i]
	post := c.data.Sources[i+1:]

	c.data.Sources = pre
	c.data.Sources = append(c.data.Sources, post...)

	// Note: c.data.ActiveSrc was already cleared above if it matched
	// handle, so there's no need to re-check it here.

	if !c.isExistingGroup(activeG) {
		return c.setActiveGroup(RootGroup)
	}

	return nil
}

// Handles returns a new slice containing the set of all source handles.
func (c *Collection) Handles() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.handles()
}

func (c *Collection) handles() []string {
	handles := make([]string, 0, len(c.data.Sources))
	for _, src := range c.data.Sources {
		if src != nil {
			handles = append(handles, src.Handle)
		}
	}

	return handles
}

// HandlesInGroup returns the set of handles in the active group.
func (c *Collection) HandlesInGroup(group string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.handlesInGroup(group)
}

func (c *Collection) handlesInGroup(group string) ([]string, error) {
	group = strings.TrimSpace(group)
	if group == "" || group == "/" {
		return c.handles(), nil
	}

	if err := c.requireGroupExists(group); err != nil {
		return nil, err
	}

	groupSrcs, err := c.sourcesInGroup(group, false)
	if err != nil {
		return nil, err
	}

	handles := make([]string, len(groupSrcs))
	for i := range groupSrcs {
		handles[i] = groupSrcs[i].Handle
	}

	return handles, nil
}

// Clone returns a deep copy of s. If s is nil, nil is returned.
func (c *Collection) Clone() *Collection {
	if c == nil {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	data := collData{
		ActiveGroup: c.data.ActiveGroup,
		ActiveSrc:   c.data.ActiveSrc,
		Sources:     make([]*Source, 0, len(c.data.Sources)),
	}

	for _, src := range c.data.Sources {
		if src != nil {
			data.Sources = append(data.Sources, src.Clone())
		}
	}

	return &Collection{
		mu:   sync.Mutex{},
		data: data,
	}
}

// Groups returns the sorted set of groups, as defined
// via the handle names.
//
// Given a set of handles:
//
//	@handle1
//	@group1/handle2
//	@group1/handle3
//	@group2/handle4
//	@group2/sub1/handle5
//	@group2/sub1/sub2/sub3/handle6
//
// Then these groups will be returned.
//
//	/
//	group1
//	group2
//	group2/sub1
//	group2/sub1/sub2
//	group2/sub1/sub2/sub3
//
// Note that default or root group is represented by "/".
func (c *Collection) Groups() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.groups()
}

func (c *Collection) groups() []string {
	groups := make([]string, 0, len(c.data.Sources)+1)
	groups = append(groups, "/")
	for _, src := range c.data.Sources {
		if src == nil {
			continue
		}
		h := src.Handle

		if !strings.ContainsRune(h, '/') {
			continue
		}

		// Trim the '@' prefix
		h = h[1:]

		parts := strings.Split(h, "/")
		parts = parts[:len(parts)-1]

		groups = append(groups, parts[0])

		for i := 1; i < len(parts); i++ {
			arr := parts[0 : i+1]
			g := strings.Join(arr, "/")
			groups = append(groups, g)
		}
	}

	slices.Sort(groups)
	groups = lo.Uniq(groups)
	return groups
}

// ActiveGroup returns the active group, which may be
// the root group, represented by "/".
func (c *Collection) ActiveGroup() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.activeGroup()
}

func (c *Collection) activeGroup() string {
	if c.data.ActiveGroup == "" {
		return "/"
	}
	return c.data.ActiveGroup
}

// IsExistingGroup returns false if group does not exist.
func (c *Collection) IsExistingGroup(group string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.isExistingGroup(group)
}

func (c *Collection) isExistingGroup(group string) bool {
	group = strings.TrimSpace(group)
	if group == "" || group == "/" {
		return true
	}

	groups := c.groups()
	return slices.Contains(groups, group)
}

// requireGroupExists returns an error if group does not exist.
func (c *Collection) requireGroupExists(group string) error {
	if !c.isExistingGroup(group) {
		return errz.Errorf("group does not exist: %s", group)
	}
	return nil
}

// SetActiveGroup sets the active group, returning an error
// if group does not exist.
func (c *Collection) SetActiveGroup(group string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.setActiveGroup(group)
}

func (c *Collection) setActiveGroup(group string) error {
	group = strings.TrimSpace(group)
	if group == "" || group == "/" {
		c.data.ActiveGroup = "/"
		return nil
	}

	if err := c.requireGroupExists(group); err != nil {
		return err
	}

	c.data.ActiveGroup = group
	return nil
}

// SourcesInGroup returns all sources that are descendants of group.
// If group is "" or "/", all sources are returned.
func (c *Collection) SourcesInGroup(group string) ([]*Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.sourcesInGroup(group, false)
}

func (c *Collection) sourcesInGroup(group string, directMembersOnly bool) ([]*Source, error) {
	group = strings.TrimSpace(group)
	if group == "" || group == "/" {
		// lo.Compact both copies the slice and drops any nil entries
		// (defense in depth; the collection should already be nil-free).
		srcs := lo.Compact(c.data.Sources)

		if directMembersOnly {
			srcs = lo.Reject(srcs, func(item *Source, _ int) bool {
				srcGroup := item.Group()
				if srcGroup == "/" || srcGroup == "" {
					return false
				}
				return srcGroup != group
			})
		}

		Sort(srcs)
		return srcs, nil
	}

	if err := c.requireGroupExists(group); err != nil {
		return nil, err
	}

	srcs := make([]*Source, 0)
	for i := range c.data.Sources {
		src := c.data.Sources[i]
		if src == nil {
			continue
		}
		srcGroup := src.Group()
		if srcGroup == group || strings.HasPrefix(srcGroup, group+"/") {
			srcs = append(srcs, src)
		}
	}

	if directMembersOnly {
		srcs = lo.Reject(srcs, func(item *Source, _ int) bool {
			return item.Group() != group
		})
	}

	Sort(srcs)
	return srcs, nil
}

// Tree returns a new Group representing the structure of the set
// starting at fromGroup downwards. If fromGroup is empty, RootGroup is used.
// The Group structure is a snapshot of the Collection at the time Tree is invoked.
// Thus, any change to Collection structure is not reflected in the Group. However,
// the Source elements of Group are pointers back to the Collection elements, and
// thus changes to the fields of a Source are reflected in the Collection.
func (c *Collection) Tree(fromGroup string) (*Group, error) {
	if c == nil {
		return nil, nil //nolint:nilnil
	}

	if fromGroup == "" {
		fromGroup = RootGroup
	}

	if err := ValidGroup(fromGroup); err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.tree(fromGroup)
}

func (c *Collection) tree(fromGroup string) (*Group, error) {
	group := &Group{
		Name:   fromGroup,
		Active: fromGroup == c.activeGroup(),
	}

	var err error
	if group.Sources, err = c.sourcesInGroup(fromGroup, true); err != nil {
		return nil, err
	}

	// This part does a bunch of repeated work, but probably doesn't matter.
	groupNames := c.groups()
	// We only want the direct children of fromGroup.
	groupNames = groupsFilterOnlyDirectChildren(fromGroup, groupNames)

	group.Groups = make([]*Group, len(groupNames))
	for i := range groupNames {
		if group.Groups[i], err = c.tree(groupNames[i]); err != nil {
			return nil, err
		}
	}

	return group, nil
}

// Group models the hierarchical group structure of a set. It can't be encoded
// directly: encode the result of [Group.Record].
type Group struct { //nolint:govet // field alignment
	// Name is the full group path, such as "prod/eu". The root group is "/".
	Name string

	// Active is true if this is the active group in the set.
	Active bool

	// Sources are the direct members of the group.
	Sources []*Source

	// Groups lists the immediate subgroups, each with its own sources and subgroups.
	Groups []*Group
}

// Counts returns counts for g.
//
// - directSrc: direct source child members of g
// - totalSrc: all source descendants of g
// - directGroup: direct group child members of g
// - totalGroup: all group descendants of g
//
// If g is empty, {0,0,0,0} is returned.
func (g *Group) Counts() (directSrc, totalSrc, directGroup, totalGroup int) {
	if g == nil {
		return 0, 0, 0, 0
	}

	directSrc = len(g.Sources)
	directGroup = len(g.Groups)

	totalSrc = directSrc
	totalGroup = directGroup

	for i := range g.Groups {
		_, srcCount, _, groupCount := g.Groups[i].Counts()
		totalSrc += srcCount
		totalGroup += groupCount
	}

	return directSrc, totalSrc, directGroup, totalGroup
}

// String returns a log/debug friendly representation.
func (g *Group) String() string {
	return g.Name
}

// AllSources returns a new flattened slice of *Source containing
// all the sources in g and its descendants.
func (g *Group) AllSources() []*Source {
	if g == nil {
		return []*Source{}
	}

	srcs := make([]*Source, 0, len(g.Sources))
	srcs = append(srcs, g.Sources...)
	for i := range g.Groups {
		srcs = append(srcs, g.Groups[i].AllSources()...)
	}

	Sort(srcs)
	return srcs
}

// Record returns g and its descendants as a [GroupRecord], which can be encoded,
// writing each location with text. It returns nil if g is nil.
func (g *Group) Record(text func(location.Loc) string) *GroupRecord {
	if g == nil {
		return nil
	}

	rec := &GroupRecord{Name: g.Name, Active: g.Active, Sources: sourceRecords(g.Sources, text)}
	if g.Groups != nil {
		rec.Groups = make([]*GroupRecord, len(g.Groups))
		for i := range g.Groups {
			rec.Groups[i] = g.Groups[i].Record(text)
		}
	}
	return rec
}

// MarshalJSON implements json.Marshaler. It always returns an error: encode the
// result of [Group.Record] instead, which chooses how locations are written.
func (g Group) MarshalJSON() ([]byte, error) {
	return nil, errz.New("source: a Group is encoded through its Record")
}

// MarshalYAML implements yaml.Marshaler. It always returns an error: encode the
// result of [Group.Record] instead, which chooses how locations are written.
func (g Group) MarshalYAML() (any, error) {
	return nil, errz.New("source: a Group is encoded through its Record")
}

// AllGroups returns a new flattened slice of Groups containing g
// and any subgroups.
func (g *Group) AllGroups() []*Group {
	if g == nil {
		return []*Group{}
	}
	groups := make([]*Group, 1, len(g.Groups)+1)
	groups[0] = g
	for i := range g.Groups {
		groups = append(groups, g.Groups[i].AllGroups()...)
	}

	SortGroups(groups)
	return groups
}

// groupsFilterOnlyDirectChildren rejects from groups any element that
// is not a direct child of parentGroup.
func groupsFilterOnlyDirectChildren(parentGroup string, groups []string) []string {
	groups = lo.Reject(groups, func(item string, _ int) bool {
		if parentGroup == "/" {
			return strings.ContainsRune(item, '/')
		}

		if !strings.HasPrefix(item, parentGroup+"/") {
			return true
		}

		item = strings.TrimPrefix(item, parentGroup+"/")
		return strings.ContainsRune(item, '/')
	})

	return groups
}

// VerifyIntegrity verifies the internal state of coll.
// Typically this func is invoked after coll has been loaded
// from config, verifying that the config is not corrupt.
// If err is returned non-nil, repaired may be returned true
// to indicate that coll has been repaired and modified. The
// caller should save the config to persist the repair.
func VerifyIntegrity(coll *Collection) (repaired bool, err error) {
	if coll == nil {
		return false, errz.New("collection is nil")
	}

	coll.mu.Lock()
	defer coll.mu.Unlock()

	handles := map[string]*Source{}
	for i := range coll.data.Sources {
		src := coll.data.Sources[i]
		if src == nil {
			return false, errz.Errorf("collection item %d is nil", i)
		}

		err := validSource(src)
		if err != nil {
			return false, errz.Wrapf(err, "collection item %d", i)
		}

		if _, exists := handles[src.Handle]; exists {
			return false, errz.Errorf("collection item %d duplicates handle %s", i, src.Handle)
		}

		handles[src.Handle] = src
	}

	if strings.TrimSpace(coll.data.ActiveSrc) != "" {
		if _, exists := handles[coll.data.ActiveSrc]; !exists {
			// The active source doesn't exist. We'll unset the active source.
			activeSrc := coll.data.ActiveSrc
			coll.data.ActiveSrc = ""
			repaired = true
			// The error doesn't say that config has been repaired, because
			// the caller still needs to save the collection to the config
			// file for the repair to take effect.
			return repaired, errz.Errorf("active source {%s} does not exist in collection", activeSrc)
		}
	}

	return repaired, nil
}

// Sort sorts a slice of sources by handle.
func Sort(srcs []*Source) {
	slices.SortFunc(srcs, func(a, b *Source) int {
		switch {
		case a == nil && b == nil:
			return 0
		case a == nil:
			return -1
		case b == nil:
			return 1
		default:
			return cmp.Compare(a.Handle, b.Handle)
		}
	})
}

// SortGroups sorts a slice of groups by name.
func SortGroups(groups []*Group) {
	slices.SortFunc(groups, func(a, b *Group) int {
		switch {
		case a == nil && b == nil:
			return 0
		case a == nil:
			return -1
		case b == nil:
			return 1
		default:
			return cmp.Compare(a.Name, b.Name)
		}
	})
}
