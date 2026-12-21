package theme

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	goyaml "github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

// DefaultName is the name of the built-in default theme. It's reserved: a
// user theme file named default.yml is ignored.
const DefaultName = "default"

var nameRegex = regexp.MustCompile(`^[a-z0-9-]+$`)

// ValidName returns true if name is a valid theme name: one or more of
// lowercase a-z, 0-9 and hyphen. A theme name is never a path.
func ValidName(name string) bool {
	return nameRegex.MatchString(name)
}

// Section is a part of a theme file holding declarations: the top-level
// styles, or the dark or light background section.
type Section string

// The sections.
const (
	SectionStyles Section = "styles"
	SectionDark   Section = "dark"
	SectionLight  Section = "light"
)

// Severity is the severity of a [Problem].
type Severity uint8

const (
	// SeverityWarning is a problem that discards one declaration (or one
	// attribute, or an unknown top-level key). The rest of the theme is
	// used.
	SeverityWarning Severity = iota

	// SeverityBroken is a problem that makes the whole theme unusable:
	// invalid YAML, a duplicate key, a top-level value of the wrong type, an
	// extends cycle, or extends naming a missing theme.
	SeverityBroken
)

// Problem is a problem found in a theme file.
type Problem struct {
	// Theme is the name of the theme with the problem.
	Theme string

	// Msg describes the problem.
	Msg string

	// Line is the 1-based line number in the theme file, or 0 if unknown.
	Line int

	// Column is the 1-based column in the theme file, or 0 if unknown. It's
	// known for invalid YAML.
	Column int

	// Severity is the problem's severity.
	Severity Severity
}

// String returns the problem as "line N, column C: msg", "line N: msg" if
// the column is unknown, or just msg if the line is unknown too.
func (p Problem) String() string {
	switch {
	case p.Line > 0 && p.Column > 0:
		return fmt.Sprintf("line %d, column %d: %s", p.Line, p.Column, p.Msg)
	case p.Line > 0:
		return fmt.Sprintf("line %d: %s", p.Line, p.Msg)
	default:
		return p.Msg
	}
}

// decl is a declaration: an element key and its style, in a section.
type decl struct {
	spec colorz.Spec
	line int
}

// File is a parsed theme file.
type File struct {
	// decls holds the valid declarations in each section, keyed by the
	// canonical element key.
	decls map[Section]map[ElementKey]decl

	// Name is the theme name (the file name without .yml).
	Name string

	// Path is the user file's path, or empty for a built-in theme.
	Path string

	// Title is the theme's display name, such as "Tokyo Night", or empty.
	// Use DisplayName for the title, or the name if there's none.
	Title string

	// Description is the theme's description.
	Description string

	// URL is where the theme or its palette comes from.
	URL string

	// Extends is the name of the parent theme, or empty for the implicit
	// parent, default.
	Extends string

	// Problems lists the problems found when parsing the file.
	Problems []Problem

	// Builtin is true for a theme embedded in sq.
	Builtin bool
}

// DisplayName returns the theme's title, or its name if it has none.
func (f *File) DisplayName() string {
	if f.Title != "" {
		return f.Title
	}
	return f.Name
}

// Broken returns true if f has a problem of SeverityBroken.
func (f *File) Broken() bool {
	return slices.ContainsFunc(f.Problems, func(p Problem) bool { return p.Severity == SeverityBroken })
}

// Keys returns the element keys f declares, in any section, in registry
// order.
func (f *File) Keys() []ElementKey {
	var keys []ElementKey
	for _, k := range allKeys() {
		for _, sect := range []Section{SectionStyles, SectionDark, SectionLight} {
			if _, ok := f.decls[sect][k]; ok {
				keys = append(keys, k)
				break
			}
		}
	}
	return keys
}

// declares returns true if section sect has at least one declaration.
func (f *File) declares(sect Section) bool {
	return len(f.decls[sect]) > 0
}

// lookup returns the declaration for k in sect.
func (f *File) lookup(sect Section, k ElementKey) (decl, bool) {
	d, ok := f.decls[sect][k]
	return d, ok
}

// ParseFile parses a theme file's contents. It never returns nil: problems,
// including a broken theme, are recorded in File.Problems.
func ParseFile(name string, data []byte) *File {
	f := &File{Name: name, decls: map[Section]map[ElementKey]decl{}} //nolint:exhaustive // Filled while parsing.
	p := &fileParser{f: f, anchors: map[string]ast.Node{}}
	p.parse(data)
	return f
}

type fileParser struct {
	f       *File
	anchors map[string]ast.Node
}

func (p *fileParser) problemf(sev Severity, node ast.Node, format string, a ...any) {
	line := 0
	if node != nil && node.GetToken() != nil {
		line = node.GetToken().Position.Line
	}
	p.f.Problems = append(p.f.Problems, Problem{
		Theme:    p.f.Name,
		Line:     line,
		Msg:      fmt.Sprintf(format, a...),
		Severity: sev,
	})
}

// unwrap resolves anchors, aliases, tags and comments around node. It
// returns nil for a nil or null node.
func (p *fileParser) unwrap(node ast.Node) ast.Node {
	for range 32 { // Bound the loop in case of alias cycles.
		switch n := node.(type) {
		case nil:
			return nil
		case *ast.NullNode:
			return nil
		case *ast.AnchorNode:
			if n.Name != nil {
				p.anchors[n.Name.GetToken().Value] = n.Value
			}
			node = n.Value
		case *ast.AliasNode:
			if n.Value == nil {
				return nil
			}
			target, ok := p.anchors[n.Value.GetToken().Value]
			if !ok {
				return nil
			}
			node = target
		case *ast.TagNode:
			node = n.Value
		case *ast.CommentGroupNode:
			return nil
		default:
			return node
		}
	}
	return nil
}

// mapping returns node as a mapping's key-value pairs, and true; or false if
// node isn't a mapping. A null node is an empty mapping.
func (p *fileParser) mapping(node ast.Node) ([]*ast.MappingValueNode, bool) {
	switch n := p.unwrap(node).(type) {
	case nil:
		return nil, true
	case *ast.MappingNode:
		return n.Values, true
	case *ast.MappingValueNode:
		return []*ast.MappingValueNode{n}, true
	default:
		return nil, false
	}
}

// keyText returns the raw text of a mapping key, so that an unquoted null
// key reads as "null" (decision 60).
func keyText(mv *ast.MappingValueNode) string {
	if mv.Key == nil || mv.Key.GetToken() == nil {
		return ""
	}
	return mv.Key.GetToken().Value
}

// scalarString returns node's value if it's a string scalar, including a
// literal or folded block scalar.
func (p *fileParser) scalarString(node ast.Node) (string, bool) {
	switch n := p.unwrap(node).(type) {
	case *ast.StringNode:
		return n.Value, true
	case *ast.LiteralNode:
		if n.Value == nil {
			return "", true
		}
		return n.Value.Value, true
	default:
		return "", false
	}
}

// collectAnchors records every anchor under node, so that an alias can refer
// to an anchor defined anywhere in the file, including under a key the
// loader otherwise ignores.
func (p *fileParser) collectAnchors(node ast.Node) {
	switch n := node.(type) {
	case *ast.AnchorNode:
		if n.Name != nil {
			p.anchors[n.Name.GetToken().Value] = n.Value
		}
		p.collectAnchors(n.Value)
	case *ast.TagNode:
		p.collectAnchors(n.Value)
	case *ast.MappingNode:
		for _, v := range n.Values {
			p.collectAnchors(v)
		}
	case *ast.MappingValueNode:
		p.collectAnchors(n.Value)
	case *ast.SequenceNode:
		for _, v := range n.Values {
			p.collectAnchors(v)
		}
	}
}

// checkAliases reports an alias under node that names no anchor. An
// undefined alias would otherwise read as null, silently changing the
// theme (extends: *missing would mean the default parent).
func (p *fileParser) checkAliases(node ast.Node) {
	switch n := node.(type) {
	case *ast.AliasNode:
		name := ""
		if n.Value != nil {
			name = n.Value.GetToken().Value
		}
		if _, ok := p.anchors[name]; !ok {
			p.problemf(SeverityBroken, n, "undefined alias *%s", name)
		}
	case *ast.AnchorNode:
		p.checkAliases(n.Value)
	case *ast.TagNode:
		p.checkAliases(n.Value)
	case *ast.MappingNode:
		for _, v := range n.Values {
			p.checkAliases(v)
		}
	case *ast.MappingValueNode:
		p.checkAliases(n.Value)
	case *ast.SequenceNode:
		for _, v := range n.Values {
			p.checkAliases(v)
		}
	}
}

func (p *fileParser) parse(data []byte) {
	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		p.yamlProblem(err)
		return
	}

	if len(file.Docs) == 0 {
		return
	}
	if len(file.Docs) > 1 {
		p.problemf(SeverityBroken, nil, "theme file has more than one YAML document")
		return
	}

	p.collectAnchors(file.Docs[0].Body)
	if p.checkAliases(file.Docs[0].Body); p.f.Broken() {
		return
	}
	top, ok := p.mapping(file.Docs[0].Body)
	if !ok {
		p.problemf(SeverityBroken, file.Docs[0].Body, "theme file must be a YAML mapping")
		return
	}

	for _, mv := range top {
		key := keyText(mv)
		switch key {
		case "title", "description", "url", "extends":
			v, ok := p.scalarString(mv.Value)
			if !ok && p.unwrap(mv.Value) != nil {
				p.problemf(SeverityBroken, mv.Key, "%s: must be a string", key)
				continue
			}
			switch key {
			case "title":
				p.f.Title = strings.TrimSpace(v)
			case "description":
				p.f.Description = strings.TrimSpace(v)
			case "url":
				p.f.URL = strings.TrimSpace(v)
			default:
				if v != "" && !ValidName(v) {
					p.problemf(SeverityBroken, mv.Key, "extends: invalid theme name %q", v)
					continue
				}
				p.f.Extends = v
			}
		case string(SectionStyles):
			p.parseStyles(SectionStyles, mv)
		case string(SectionDark), string(SectionLight):
			p.parseBackground(Section(key), mv)
		default:
			p.problemf(SeverityWarning, mv.Key, "unknown top-level key %q", key)
		}
	}
}

// parseBackground parses a dark or light section, which holds a styles
// mapping.
func (p *fileParser) parseBackground(sect Section, mv *ast.MappingValueNode) {
	entries, ok := p.mapping(mv.Value)
	if !ok {
		p.problemf(SeverityBroken, mv.Key, "%s: must be a mapping", sect)
		return
	}
	for _, e := range entries {
		if keyText(e) != string(SectionStyles) {
			p.problemf(SeverityWarning, e.Key, "%s: unknown key %q", sect, keyText(e))
			continue
		}
		p.parseStyles(sect, e)
	}
}

// parseStyles parses a styles mapping into section sect.
func (p *fileParser) parseStyles(sect Section, mv *ast.MappingValueNode) {
	entries, ok := p.mapping(mv.Value)
	if !ok {
		p.problemf(SeverityBroken, mv.Key, "%s: styles must be a mapping", sect)
		return
	}

	if p.f.decls[sect] == nil {
		p.f.decls[sect] = map[ElementKey]decl{}
	}

	for _, e := range entries {
		keyStr := keyText(e)
		k, err := ParseKey(keyStr)
		if err != nil {
			p.problemf(SeverityWarning, e.Key, "%s", err.Error())
			continue
		}

		spec, ok := p.parseValue(keyStr, e)
		if !ok {
			continue
		}
		p.f.decls[sect][k] = decl{spec: spec, line: e.Key.GetToken().Position.Line}
	}
}

// parseValue parses an element value: a mapping with optional fg, bg and
// attrs. It returns false if the declaration must be discarded.
func (p *fileParser) parseValue(keyStr string, e *ast.MappingValueNode) (colorz.Spec, bool) {
	var spec colorz.Spec
	n := p.unwrap(e.Value)
	if n == nil {
		p.problemf(SeverityWarning, e.Key, "%s: value must be a mapping",
			keyStr)
		return spec, false
	}
	entries, ok := p.mapping(n)
	if !ok {
		p.problemf(SeverityWarning, e.Key, "%s: value must be a mapping", keyStr)
		return spec, false
	}

	for _, f := range entries {
		field := keyText(f)
		switch field {
		case "fg", "bg":
			c, ok := p.parseColor(keyStr, field, f)
			if !ok {
				return spec, false
			}
			if field == "fg" {
				spec.Fg = c
			} else {
				spec.Bg = c
			}
		case "attrs":
			attrs, ok := p.parseAttrs(keyStr, f)
			if !ok {
				return spec, false
			}
			spec.Attrs = attrs
		default:
			p.problemf(SeverityWarning, f.Key, "%s: unknown key %q", keyStr, field)
		}
	}
	return spec, true
}

func (p *fileParser) parseColor(keyStr, field string, f *ast.MappingValueNode) (colorz.Color, bool) {
	switch n := p.unwrap(f.Value).(type) {
	case *ast.IntegerNode:
		v, err := strconv.Atoi(n.GetToken().Value)
		if err != nil || v < 16 || v > 255 {
			p.problemf(SeverityWarning, f.Key, "%s: %s: color index must be 16-255: %s",
				keyStr, field, n.GetToken().Value)
			return colorz.Color{}, false
		}
		return colorz.IndexColor(uint8(v)), true
	case *ast.StringNode:
		s := n.Value
		if c, ok := colorz.NamedColor(s); ok {
			return c, true
		}
		if c, ok := colorz.ParseHex(s); ok {
			return c, true
		}
		if _, err := strconv.Atoi(s); err == nil {
			p.problemf(SeverityWarning, f.Key, "%s: %s: color index must be an unquoted number: %q",
				keyStr, field, s)
			return colorz.Color{}, false
		}
		p.problemf(SeverityWarning, f.Key, "%s: %s: invalid color %q", keyStr, field, s)
		return colorz.Color{}, false
	default:
		p.problemf(SeverityWarning, f.Key, "%s: %s: invalid color", keyStr, field)
		return colorz.Color{}, false
	}
}

func (p *fileParser) parseAttrs(keyStr string, f *ast.MappingValueNode) (colorz.Attr, bool) {
	var attrs colorz.Attr
	switch n := p.unwrap(f.Value).(type) {
	case nil:
		return 0, true
	case *ast.SequenceNode:
		for _, v := range n.Values {
			s, ok := p.scalarString(v)
			if !ok {
				p.problemf(SeverityWarning, v, "%s: attrs: invalid attribute", keyStr)
				continue
			}
			a, ok := colorz.NamedAttr(s)
			if !ok {
				p.problemf(SeverityWarning, v, "%s: attrs: unknown attribute %q", keyStr, s)
				continue
			}
			attrs |= a
		}
		return attrs, true
	default:
		p.problemf(SeverityWarning, f.Key, "%s: attrs: must be a list", keyStr)
		return 0, false
	}
}

// yamlProblem records err, from parsing the file's YAML, as a problem that
// breaks the theme, with its position if the error has one. The parser's
// message has the position in a "[line:col]" prefix; the problem records it
// in Line and Column instead.
func (p *fileParser) yamlProblem(err error) {
	var ye goyaml.Error
	if !errors.As(err, &ye) {
		p.problemf(SeverityBroken, nil, "invalid YAML: %s", oneLine(err.Error()))
		return
	}
	if ye.GetToken() == nil || ye.GetToken().Position == nil {
		// The parser's Error formats the position, so only its message is
		// safe to use here.
		p.problemf(SeverityBroken, nil, "invalid YAML: %s", oneLine(ye.GetMessage()))
		return
	}
	pos := ye.GetToken().Position
	p.f.Problems = append(p.f.Problems, Problem{
		Theme:    p.f.Name,
		Line:     pos.Line,
		Column:   pos.Column,
		Msg:      "invalid YAML: " + oneLine(ye.GetMessage()),
		Severity: SeverityBroken,
	})
}

// oneLine returns the first line of s.
func oneLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
