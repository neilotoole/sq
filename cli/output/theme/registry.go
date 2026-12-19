package theme

import (
	"slices"
	"strings"
	"sync"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Scope restricts an element to one kind of output: an output format
// (table, csv, json, yaml, xml) or code (syntax, and its children sql, slq
// and mermaid). The zero value is no scope.
type Scope string

// The scopes.
const (
	ScopeNone    Scope = ""
	ScopeTable   Scope = "table"
	ScopeCSV     Scope = "csv"
	ScopeJSON    Scope = "json"
	ScopeYAML    Scope = "yaml"
	ScopeXML     Scope = "xml"
	ScopeSyntax  Scope = "syntax"
	ScopeSQL     Scope = "sql"
	ScopeSLQ     Scope = "slq"
	ScopeMermaid Scope = "mermaid"
)

// Scopes returns every scope, in registry order.
func Scopes() []Scope {
	return []Scope{
		ScopeTable, ScopeCSV, ScopeJSON, ScopeYAML, ScopeXML,
		ScopeSyntax, ScopeSQL, ScopeSLQ, ScopeMermaid,
	}
}

// Parent returns the scope's parent scope: syntax for sql, slq and mermaid,
// else none.
func (s Scope) Parent() Scope {
	switch s { //nolint:exhaustive // Only the code scopes have a parent.
	case ScopeSQL, ScopeSLQ, ScopeMermaid:
		return ScopeSyntax
	default:
		return ScopeNone
	}
}

// IsCode returns true for syntax and its child scopes.
func (s Scope) IsCode() bool {
	return s == ScopeSyntax || s.Parent() == ScopeSyntax
}

// chain returns s followed by its ancestors, ending with ScopeNone.
func (s Scope) chain() []Scope {
	var c []Scope
	for sc := s; sc != ScopeNone; sc = sc.Parent() {
		c = append(c, sc)
	}
	return append(c, ScopeNone)
}

// Group is an element group: diff, progress or stack. Groups aren't scopes:
// their elements don't inherit from base elements by the scope rule, only
// through explicit fallbacks.
type Group string

// The element groups.
const (
	GroupDiff     Group = "diff"
	GroupProgress Group = "progress"
	GroupStack    Group = "stack"
)

// Base elements. They apply everywhere, and can be refined by scope.
const (
	Header          = "header"
	Key             = "key"
	String          = "string"
	Number          = "number"
	Bool            = "bool"
	Null            = "null"
	Datetime        = "datetime"
	Duration        = "duration"
	Bytes           = "bytes"
	Unknown         = "unknown"
	Punc            = "punc"
	Handle          = "handle"
	Active          = "active"
	Location        = "location"
	Name            = "name"
	Tag             = "tag"
	Muted           = "muted"
	Label           = "label"
	Hint            = "hint"
	Error           = "error"
	ErrorHilite     = "error-hilite"
	Warning         = "warning"
	Success         = "success"
	UpdateAvailable = "update-available"
	Enabled         = "enabled"
	Disabled        = "disabled"
)

// Scope-only elements: valid only with the given scopes.
const (
	Keyword = "keyword" // syntax, sql, slq, mermaid
	Comment = "comment" // syntax, sql, slq, mermaid
	Type    = "type"    // syntax, sql, slq, mermaid
	Anchor  = "anchor"  // yaml
	Alias   = "alias"   // yaml
	Attr    = "attr"    // xml
)

// Variants.
const (
	VariantUUID        = "uuid"
	VariantInt         = "int"
	VariantFloat       = "float"
	VariantDecimal     = "decimal"
	VariantDate        = "date"
	VariantTime        = "time"
	VariantQuote       = "quote"
	VariantBrace       = "brace"
	VariantBracket     = "bracket"
	VariantParen       = "paren"
	VariantColon       = "colon"
	VariantComma       = "comma"
	VariantSemicolon   = "semicolon"
	VariantDot         = "dot"
	VariantOperator    = "operator"
	VariantDeclaration = "declaration" // xml only
)

// baseElements lists the base elements in registry order.
var baseElements = []string{
	Header, Key, String, Number, Bool, Null, Datetime, Duration, Bytes, Unknown, Punc,
	Handle, Active, Location, Name, Tag,
	Muted, Label, Hint,
	Error, ErrorHilite, Warning, Success, UpdateAvailable, Enabled, Disabled,
}

// kindVariants are the variants for data kinds. They apply to data values
// only, so they're not valid in code scopes.
var kindVariants = map[string][]string{
	String:   {VariantUUID},
	Number:   {VariantInt, VariantFloat, VariantDecimal},
	Datetime: {VariantDate, VariantTime},
}

// puncVariants are the punctuation variants, valid in every scope.
var puncVariants = []string{
	VariantQuote, VariantBrace, VariantBracket, VariantParen, VariantColon,
	VariantComma, VariantSemicolon, VariantDot, VariantOperator,
}

// scopeElements are the scope-only elements for each scope.
var scopeElements = map[Scope][]string{ //nolint:exhaustive // Only these scopes have scope-only elements.
	ScopeSyntax:  {Keyword, Comment, Type},
	ScopeSQL:     {Keyword, Comment, Type},
	ScopeSLQ:     {Keyword, Comment, Type},
	ScopeMermaid: {Keyword, Comment, Type},
	ScopeYAML:    {Anchor, Alias},
	ScopeXML:     {Attr},
}

// groupElements are the elements of each group.
var groupElements = map[Group][]string{
	GroupDiff:     {"command", "header", "hunk", "hunk-comment", "insertion", "deletion", "context"},
	GroupProgress: {"bar", "percent", "size", "memory", "message", "timer", "waiting", "warning", "error"},
	GroupStack:    {"frame", "error", "error-type"},
}

// groups lists the groups in registry order.
var groups = []Group{GroupDiff, GroupProgress, GroupStack}

// fallbacks maps an element to its explicit fallback element. The fallback
// keeps the requested scope. Group elements are keyed "group.element" and
// fall back to base elements.
var fallbacks = map[string]string{
	Label:    Muted,
	Hint:     Muted,
	Enabled:  Success,
	Disabled: Warning,
	Comment:  Muted,
	Anchor:   Muted,
	Alias:    Muted,
	Attr:     Key,
	Type:     Keyword,

	"diff.context":     Muted,
	"diff.insertion":   Success,
	"diff.deletion":    Error,
	"stack.frame":      Muted,
	"progress.size":    Muted,
	"progress.memory":  Muted,
	"progress.message": Muted,
	"progress.error":   Error,
	"progress.warning": Warning,
}

// ElementKey identifies a themeable element: a base or scope-only element,
// optionally scoped and refined by a variant, or a group element. Use
// [ParseKey] to parse one from theme file syntax.
type ElementKey struct {
	Scope   Scope
	Group   Group
	Element string
	Variant string
}

// String returns k in theme file syntax, e.g. "json.punc.colon".
func (k ElementKey) String() string {
	var parts []string
	switch {
	case k.Group != "":
		parts = append(parts, string(k.Group))
	case k.Scope != ScopeNone:
		parts = append(parts, string(k.Scope))
	}
	parts = append(parts, k.Element)
	if k.Variant != "" {
		parts = append(parts, k.Variant)
	}
	return strings.Join(parts, ".")
}

// isScopeOnly returns true if el is a scope-only element.
func isScopeOnly(el string) bool {
	for _, els := range scopeElements {
		if slices.Contains(els, el) {
			return true
		}
	}
	return false
}

// variantsFor returns the variants valid for el in scope sc.
func variantsFor(sc Scope, el string) []string {
	switch {
	case el == Punc:
		if sc == ScopeXML {
			return append(slices.Clone(puncVariants), VariantDeclaration)
		}
		return puncVariants
	case sc.IsCode():
		return nil
	default:
		return kindVariants[el]
	}
}

// ParseKey parses s, a key in theme file syntax, into an ElementKey. It
// returns an error if s isn't a valid key: an unknown scope, group, element
// or variant, or an invalid combination (a scope-only element without its
// scope, a kind variant in a code scope, and so on).
func ParseKey(s string) (ElementKey, error) {
	parts := strings.Split(s, ".")
	if slices.Contains(parts, "") {
		return ElementKey{}, errz.Errorf("invalid element key %q", s)
	}

	if g := Group(parts[0]); slices.Contains(groups, g) {
		if len(parts) != 2 || !slices.Contains(groupElements[g], parts[1]) {
			return ElementKey{}, errz.Errorf("unknown element %q", s)
		}
		return ElementKey{Group: g, Element: parts[1]}, nil
	}

	var k ElementKey
	if sc := Scope(parts[0]); slices.Contains(Scopes(), sc) {
		k.Scope = sc
		parts = parts[1:]
		if len(parts) == 0 {
			return ElementKey{}, errz.Errorf("invalid element key %q: no element", s)
		}
	}

	k.Element = parts[0]
	switch {
	case slices.Contains(baseElements, k.Element):
	case slices.Contains(scopeElements[k.Scope], k.Element):
	case isScopeOnly(k.Element):
		return ElementKey{}, errz.Errorf("invalid element key %q: element %q is not valid in this scope",
			s, k.Element)
	default:
		return ElementKey{}, errz.Errorf("unknown element %q", s)
	}

	switch len(parts) {
	case 1:
	case 2:
		if !slices.Contains(variantsFor(k.Scope, k.Element), parts[1]) {
			return ElementKey{}, errz.Errorf("invalid element key %q: unknown variant %q", s, parts[1])
		}
		k.Variant = parts[1]
	default:
		return ElementKey{}, errz.Errorf("invalid element key %q", s)
	}

	return k, nil
}

// MustParseKey is like [ParseKey], but panics on error. It's for keys
// defined in code.
func MustParseKey(s string) ElementKey {
	k, err := ParseKey(s)
	if err != nil {
		panic(err)
	}
	return k
}

// AllKeys returns every valid element key, in registry order: unscoped base
// elements and their variants, then each scope's, then the groups'.
func AllKeys() []ElementKey {
	return slices.Clone(allKeys())
}

var allKeys = sync.OnceValue(func() []ElementKey {
	var keys []ElementKey
	addScope := func(sc Scope) {
		els := slices.Clone(baseElements)
		els = append(els, scopeElements[sc]...)
		for _, el := range els {
			keys = append(keys, ElementKey{Scope: sc, Element: el})
			for _, v := range variantsFor(sc, el) {
				keys = append(keys, ElementKey{Scope: sc, Element: el, Variant: v})
			}
		}
	}

	addScope(ScopeNone)
	for _, sc := range Scopes() {
		addScope(sc)
	}
	for _, g := range groups {
		for _, el := range groupElements[g] {
			keys = append(keys, ElementKey{Group: g, Element: el})
		}
	}

	return keys
})

// BaseKeys returns the keys a theme author typically sets: the unscoped
// base elements, the scope-only elements under their main scope (such as
// syntax.keyword), syntax.name, and the group elements. Scoped and variant keys are
// omitted, as is unknown, which only styles values of a type sq can't
// classify, so query output never uses it. Used by `sq config theme show`.
func BaseKeys() []ElementKey {
	var keys []ElementKey
	for _, el := range baseElements {
		if el == Unknown {
			continue
		}
		keys = append(keys, ElementKey{Element: el})
	}
	for _, sc := range []Scope{ScopeSyntax, ScopeYAML, ScopeXML} {
		for _, el := range scopeElements[sc] {
			keys = append(keys, ElementKey{Scope: sc, Element: el})
			if sc == ScopeSyntax && el == Keyword {
				// syntax.name isn't scope-only (it's name in the syntax
				// scope), but themes set it so SQL identifiers don't take
				// name's color, so it's listed with the code elements.
				keys = append(keys, ElementKey{Scope: ScopeSyntax, Element: Name})
			}
		}
	}
	for _, g := range groups {
		for _, el := range groupElements[g] {
			keys = append(keys, ElementKey{Group: g, Element: el})
		}
	}
	return keys
}

// homeScope returns the scope a scope-only element belongs to by default:
// syntax for keyword, comment and type; yaml for anchor and alias; xml for
// attr.
func homeScope(el string) Scope {
	switch el {
	case Anchor, Alias:
		return ScopeYAML
	case Attr:
		return ScopeXML
	default:
		return ScopeSyntax
	}
}

// normalize returns k with its scope adjusted so that k is valid: a
// scope-only element (or the xml-only declaration variant) requested in a
// scope where it isn't valid moves to its home scope, so an unscoped request
// for "keyword" means syntax.keyword. Kind variants requested in a code scope
// are kept: the search falls through to the unscoped variant.
func normalize(k ElementKey) ElementKey {
	if k.Group != "" {
		return k
	}
	if isScopeOnly(k.Element) && !slices.Contains(scopeElements[k.Scope], k.Element) {
		k.Scope = homeScope(k.Element)
	}
	if k.Variant == VariantDeclaration {
		k.Scope = ScopeXML
	}
	return k
}

// candidates returns the keys a theme is searched for, for k, most specific
// first: scope ranks above variant (decision 41), so a JSON colon searches
// json.punc.colon, json.punc, punc.colon, punc. Scope-only elements are
// searched only in scopes where they're valid.
func candidates(k ElementKey) []ElementKey {
	if k.Group != "" {
		return []ElementKey{k}
	}

	var cands []ElementKey
	for _, sc := range k.Scope.chain() {
		if isScopeOnly(k.Element) && !slices.Contains(scopeElements[sc], k.Element) {
			continue
		}
		if k.Variant != "" {
			cands = append(cands, ElementKey{Scope: sc, Element: k.Element, Variant: k.Variant})
		}
		cands = append(cands, ElementKey{Scope: sc, Element: k.Element})
	}
	return cands
}

// fallbackOf returns the explicit fallback for k, keeping k's scope, and
// true; or false if k has none. A group element's fallback is an unscoped
// base element.
func fallbackOf(k ElementKey) (ElementKey, bool) {
	if k.Group != "" {
		el, ok := fallbacks[string(k.Group)+"."+k.Element]
		if !ok {
			return ElementKey{}, false
		}
		return ElementKey{Element: el}, true
	}

	el, ok := fallbacks[k.Element]
	if !ok {
		return ElementKey{}, false
	}

	return normalize(ElementKey{Scope: k.Scope, Element: el}), true
}
