package typetest

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// DiffMeta compares the inspect metadata got with want's expected
// base_type, type_schema, column_type, type_params, underlying_type, kind,
// nullable, default_value, identity, auto_increment, generated and
// generated_expr, and its collation if want.Collation is set. path names the
// inspect path that produced got, e.g. "TableMetadata" or "SourceMetadata".
// It returns one message per mismatched field, or nil if all match. Each
// message names path, the column, its declaration, serverVer and the field.
// type_params and underlying_type are compared, and shown, as JSON.
func DiffMeta(path, serverVer string, got *metadata.Column, want Column) []string {
	var msgs []string
	add := func(field, wantVal, gotVal string) {
		msgs = append(msgs, fmt.Sprintf("%s: column %s (%s) on server %s: %s: want %s, got %s",
			path, want.Name, want.Case.Decl, serverVer, field, wantVal, gotVal))
	}
	diff := func(field string, wantVal, gotVal any) {
		if wantVal != gotVal {
			add(field, fmtVal(wantVal), fmtVal(gotVal))
		}
	}
	diffJSON := func(field string, wantVal, gotVal any) {
		if w, g := fmtJSON(wantVal), fmtJSON(gotVal); w != g {
			add(field, w, g)
		}
	}

	// Check the time zone contract even if a case expects the same invalid
	// combination that the driver produced.
	checkZone := func(field string, p *sqlz.TypeParams) {
		if p == nil || p.TimeZone.Clause == "" {
			return
		}
		z := p.TimeZone
		if z.Name != "" || (z.Clause != sqlz.WithTimeZone && z.Clause != sqlz.WithLocalTimeZone) {
			add(field, "one SQL time zone clause or a zone name", fmtJSON(z))
		}
	}
	checkZone("type_params.time_zone", got.TypeParams)
	if got.UnderlyingType != nil {
		checkZone("underlying_type.type_params.time_zone", got.UnderlyingType.TypeParams)
	}

	diff("base_type", want.BaseType, got.BaseType)
	diff("type_schema", want.TypeSchema, got.TypeSchema)
	diff("column_type", want.ColumnType, got.ColumnType)
	diffJSON("type_params", &want.TypeParams, got.TypeParams)
	diffJSON("underlying_type", want.UnderlyingType, got.UnderlyingType)
	diff("kind", want.Kind, got.Kind)
	diff("nullable", want.Nullable, got.Nullable)
	diff("default_value", want.Default, got.DefaultValue)
	diff("identity", want.Identity, got.Identity)
	diff("auto_increment", want.AutoIncrement, got.AutoIncrement)
	diff("generated", want.Generated, got.Generated)
	diff("generated_expr", want.GeneratedExpr, got.GeneratedExpr)
	if want.Collation.Set {
		diff("collation", want.Collation.Val, got.Collation)
	}
	return msgs
}

// MatchQueryErr returns nil if err, returned by query, matches col's
// expected query error: err is non-nil, and its text contains both col.Name
// and col.QueryErr.Val. Requiring the column name keeps an unrelated error,
// or another column's, from satisfying the expectation. A mention of the
// column inside the query text doesn't count: libsq.QuerySQL wraps an error
// from sending the query with the query itself, which names the column. The
// name matches regardless of case, since some databases (Oracle) report names
// in upper case.
//
// If col.QueryErrUnnamed is true, the column name isn't required, but the
// text must then appear outside the query text, so that an unrelated error
// wrapped with a query that happens to contain the text doesn't match.
func MatchQueryErr(err error, col Column, query string) error {
	if err == nil {
		return errz.Errorf("column %s (%s): want query error containing {%s}, got no error",
			col.Name, col.Case.Decl, col.QueryErr.Val)
	}

	msg := err.Error()
	withoutQuery := strings.ReplaceAll(msg, query, "")
	if col.QueryErrUnnamed {
		if !strings.Contains(withoutQuery, col.QueryErr.Val) {
			return errz.Errorf("column %s (%s): want query error containing {%s} outside the query, got: %s",
				col.Name, col.Case.Decl, col.QueryErr.Val, msg)
		}
		return nil
	}

	if !strings.Contains(strings.ToLower(withoutQuery), strings.ToLower(col.Name)) ||
		!strings.Contains(msg, col.QueryErr.Val) {
		return errz.Errorf("column %s (%s): want query error containing {%s} and the column name, got: %s",
			col.Name, col.Case.Decl, col.QueryErr.Val, msg)
	}
	return nil
}

// TypeFields holds the fields a column_type is rebuilt from, as they appear in
// sq inspect's JSON output: base_type, type_schema, type_params and nullable.
// For an underlying_type, only BaseType and TypeParams are set. See
// Config.Rebuild.
type TypeFields struct {
	TypeParams *sqlz.TypeParams `json:"type_params,omitzero"`
	BaseType   string           `json:"base_type"`
	TypeSchema string           `json:"type_schema,omitempty"`
	Nullable   bool             `json:"nullable"`
}

// RebuildFunc rebuilds a column_type from f by the driver's rebuild rule.
type RebuildFunc func(f TypeFields) string

// DiffRebuild checks the rebuild rule on got, the inspect metadata from the
// path named by path. The column_type that rebuild builds from got's type
// fields must be want.RebuiltColumnType, which is the expected column_type
// unless the case says otherwise (or if it's empty, in a Column built by
// hand). Where want has an underlying_type, the column_type rebuilt from
// the base_type and type_params of the underlying_type in the inspect output
// must be want.UnderlyingType.ColumnType, and the output must have one if
// got does. A rule that panics is reported as a failure, and the other
// rebuild is still checked.
// An underlying_type that's expected but not in got, or in got but not
// expected, is DiffMeta's to report.
//
// The fields are read from got as sq inspect --json prints a table: got is
// written by the JSON metadata writer's table output and decoded, so a field
// that output drops can't be used, and each field is read only under its
// exact key (see decodeExact). Columns from both inspect paths are
// written as a table, so a field dropped only from the source output (sq
// inspect --json @src) isn't caught here. The result is compared with the
// expected value, not with got's column_type, so that a bug in the driver's
// formatter can't pass its own test.
//
// DiffRebuild returns nil if rebuild is nil or the column is exempt
// (want.RebuildExempt), and otherwise one message per failure, as DiffMeta
// does.
func DiffRebuild(path, serverVer string, rebuild RebuildFunc, got *metadata.Column, want Column) []string {
	return diffRebuild(path, serverVer, rebuild, got, want, inspectColumnJSON)
}

// diffRebuild is DiffRebuild, with colJSON returning got as the inspect JSON
// prints it. Tests replace colJSON to check what DiffRebuild does with
// output that differs from got.
func diffRebuild(path, serverVer string, rebuild RebuildFunc, got *metadata.Column, want Column,
	colJSON func(*metadata.Column) ([]byte, error),
) []string {
	if rebuild == nil || want.RebuildExempt != "" {
		return nil
	}

	prefix := fmt.Sprintf("%s: column %s (%s) on server %s", path, want.Name, want.Case.Decl, serverVer)
	b, err := colJSON(got)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", prefix, err)}
	}
	var fields columnFields
	if err = decodeExact(b, &fields); err != nil {
		return []string{fmt.Sprintf("%s: %v", prefix, err)}
	}
	tf := TypeFields{
		TypeParams: fields.TypeParams, BaseType: fields.BaseType,
		TypeSchema: fields.TypeSchema, Nullable: fields.Nullable,
	}

	wantRebuilt := want.RebuiltColumnType
	if wantRebuilt == "" {
		wantRebuilt = want.ColumnType
	}
	var msgs []string
	// The fields are formatted before the rule is called, so that a rule
	// that changes them can't change what the message shows.
	shown := fmtJSON(tf)
	rebuilt, err := callRebuild(rebuild, tf)
	switch {
	case err != nil:
		msgs = append(msgs, fmt.Sprintf("%s: rebuild from %s: %v", prefix, shown, err))
	case rebuilt != wantRebuilt:
		msgs = append(msgs, fmt.Sprintf("%s: column_type rebuilt from %s: want %s, got %s",
			prefix, shown, fmtVal(wantRebuilt), fmtVal(rebuilt)))
	}
	if want.UnderlyingType == nil {
		return msgs
	}
	u := fields.UnderlyingType
	if u == nil {
		if got.UnderlyingType == nil {
			// Missing from the metadata too: DiffMeta reports that.
			return msgs
		}
		// The output dropped it, which DiffMeta, comparing Go values,
		// can't see.
		return append(msgs, fmt.Sprintf("%s: underlying_type: want %s, but the inspect JSON has none",
			prefix, fmtJSON(want.UnderlyingType)))
	}
	// An underlying type has no nullable or type_schema of its own: only
	// its base_type and type_params are passed to the rule.
	uFields := TypeFields{BaseType: u.BaseType, TypeParams: u.TypeParams}
	uShown := fmtJSON(u)
	uRebuilt, err := callRebuild(rebuild, uFields)
	if err != nil {
		return append(msgs, fmt.Sprintf("%s: underlying_type rebuild from %s: %v", prefix, uShown, err))
	}
	if uRebuilt != want.UnderlyingType.ColumnType {
		msgs = append(msgs, fmt.Sprintf("%s: underlying_type column_type rebuilt from %s: want %s, got %s",
			prefix, uShown, fmtVal(want.UnderlyingType.ColumnType), fmtVal(uRebuilt)))
	}
	return msgs
}

// columnFields holds the fields DiffRebuild reads from a column in sq
// inspect's JSON output. It's decoded by decodeExact, so it must stay a
// flat struct (see checkFlat).
type columnFields struct {
	TypeParams     *sqlz.TypeParams  `json:"type_params"`
	UnderlyingType *underlyingFields `json:"underlying_type"`
	BaseType       string            `json:"base_type"`
	TypeSchema     string            `json:"type_schema"`
	Nullable       bool              `json:"nullable"`
}

// underlyingFields holds the fields an underlying_type is rebuilt from, as
// they appear in sq inspect's JSON output.
type underlyingFields struct {
	TypeParams *sqlz.TypeParams `json:"type_params,omitzero"`
	BaseType   string           `json:"base_type"`
}

// decodeExact decodes the JSON object raw into v, a pointer to a flat struct
// (see checkFlat), reading each field only under its exact key.
// json.Unmarshal alone matches keys regardless of case: it would read
// "TYPE_SCHEMA": "dbo" as a type_schema of dbo, where a client reading
// .type_schema gets null, and it would let a later "UNSIGNED": false
// override "unsigned": true, where a client reading .type_params.unsigned
// gets true. So raw is first decoded into maps, whose keys match exactly,
// and only the keys v's fields name, in v and in each struct it holds, are
// kept for json.Unmarshal: a key in another case reads as absent, as it does
// for a client. Data after the object is an error.
func decodeExact(raw []byte, v any) error {
	t := reflect.TypeOf(v)
	checkFlat(t)
	dec := json.NewDecoder(bytes.NewReader(raw))
	// Numbers stay json.Number, so that re-encoding them doesn't round
	// those beyond float64's precision.
	dec.UseNumber()
	var m any
	if err := dec.Decode(&m); err != nil {
		return errz.Wrap(err, "decode inspect JSON")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errz.New("decode inspect JSON: data after the column object")
	}
	b, err := json.Marshal(keepExactKeys(m, t))
	if err != nil {
		return errz.Wrap(err, "encode filtered inspect JSON")
	}
	if err = json.Unmarshal(b, v); err != nil {
		return errz.Wrap(err, "decode inspect JSON fields")
	}
	return nil
}

// checkFlat panics unless t is a flat struct type, or pointers to one: each
// field is exported, not embedded, and named by its json tag in lowercase
// letters, digits and underscores, with no tag option but omitempty and
// omitzero (which don't change decoding), no two fields have the same name,
// each field is a bool, string or number, a flat struct, or pointers to one
// of those, and no type decodes itself (with UnmarshalJSON or
// UnmarshalText). keepExactKeys filters only such a type correctly: with
// embedded fields, untagged or unusual names, slices or custom decoding,
// matching what encoding/json would decode needs more than it does, and an
// option such as string would decode a value a client reads differently.
// The types DiffRebuild decodes are flat, and a change that makes one not
// flat panics on the first rebuild check, rather than filtering it wrongly.
func checkFlat(t reflect.Type) {
	t = derefType(t)
	if t.Kind() != reflect.Struct {
		panic(fmt.Sprintf("typetest: %s is not a struct", t))
	}
	if decodesItself(t) {
		panic(fmt.Sprintf("typetest: %s decodes itself", t))
	}
	names := map[string]bool{}
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case !f.IsExported() || f.Anonymous:
			panic(fmt.Sprintf("typetest: %s.%s: field is unexported or embedded", t, f.Name))
		case !flatName.MatchString(name):
			panic(fmt.Sprintf("typetest: %s.%s: json name %q is not lowercase letters, digits and underscores",
				t, f.Name, name))
		case !flatOpts(opts):
			panic(fmt.Sprintf("typetest: %s.%s: json tag options %q are not only omitempty and omitzero",
				t, f.Name, opts))
		case names[name]:
			panic(fmt.Sprintf("typetest: %s.%s: json name %q is used twice", t, f.Name, name))
		}
		names[name] = true
		ft := derefType(f.Type)
		if decodesItself(ft) {
			panic(fmt.Sprintf("typetest: %s.%s: field of type %s decodes itself", t, f.Name, f.Type))
		}
		switch ft.Kind() { //nolint:exhaustive // default rejects the rest
		case reflect.Bool, reflect.String,
			reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
			reflect.Float32, reflect.Float64:
		case reflect.Struct:
			checkFlat(ft)
		default:
			panic(fmt.Sprintf("typetest: %s.%s: field of type %s is not supported", t, f.Name, f.Type))
		}
	}
}

// flatName matches the json names checkFlat accepts.
var flatName = regexp.MustCompile(`^[a-z0-9_]+$`)

// flatOpts reports whether opts, the options in a json tag, are only
// omitempty and omitzero.
func flatOpts(opts string) bool {
	if opts == "" {
		return true
	}
	for o := range strings.SplitSeq(opts, ",") {
		if o != "omitempty" && o != "omitzero" {
			return false
		}
	}
	return true
}

// decodesItself reports whether t, or a pointer to t, implements
// json.Unmarshaler or encoding.TextUnmarshaler. A pointer's methods include
// its element's, so checking the pointer covers both.
func decodesItself(t reflect.Type) bool {
	for _, i := range []reflect.Type{reflect.TypeFor[json.Unmarshaler](), reflect.TypeFor[encoding.TextUnmarshaler]()} {
		if reflect.PointerTo(t).Implements(i) {
			return true
		}
	}
	return false
}

// keepExactKeys returns v, a value decoded from JSON, keeping only the
// object keys that name a field of t exactly, each value filtered by its
// field's type in turn. t is a flat struct type, or pointers to one (see
// checkFlat). A v that isn't an object, or a t that isn't a struct, is
// returned as is.
func keepExactKeys(v any, t reflect.Type) any {
	t = derefType(t)
	obj, ok := v.(map[string]any)
	if !ok || t.Kind() != reflect.Struct {
		return v
	}
	out := map[string]any{}
	for i := range t.NumField() {
		f := t.Field(i)
		name := jsonName(f)
		if val, ok := obj[name]; ok {
			out[name] = keepExactKeys(val, f.Type)
		}
	}
	return out
}

// jsonName returns the name in f's json tag.
func jsonName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	return name
}

// derefType returns t with any pointers followed.
func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

// callRebuild returns rebuild(f), or an error if rebuild panics, so that a
// panic in a driver's rule is reported against the column whose fields
// caused it.
func callRebuild(rebuild RebuildFunc, f TypeFields) (s string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errz.Errorf("rule panicked: %v", r)
		}
	}()
	return rebuild(f), nil
}

// inspectColumnJSON returns col as sq inspect --json prints a table: the
// JSON metadata writer's table output for a table holding only col,
// monochrome, with the column's object extracted.
func inspectColumnJSON(col *metadata.Column) ([]byte, error) {
	pr := output.NewPrinting()
	pr.EnableColor(false)
	buf := &bytes.Buffer{}
	tbl := &metadata.Table{Name: "t", Columns: []*metadata.Column{col}}
	if err := jsonw.NewMetadataWriter(buf, pr).TableMetadata(tbl); err != nil {
		return nil, errz.Wrap(err, "write inspect JSON")
	}

	return tableColumnJSON(buf.Bytes())
}

// tableColumnJSON returns the one column of b, a table as the JSON metadata
// writer prints it. The columns are read only under the exact key
// "columns", as a client reads them.
func tableColumnJSON(b []byte) ([]byte, error) {
	var tbl map[string]json.RawMessage
	if err := json.Unmarshal(b, &tbl); err != nil {
		return nil, errz.Wrap(err, "decode inspect JSON")
	}
	raw, ok := tbl["columns"]
	if !ok {
		return nil, errz.New("inspect JSON: no columns key")
	}
	var cols []json.RawMessage
	if err := json.Unmarshal(raw, &cols); err != nil {
		return nil, errz.Wrap(err, "decode inspect JSON columns")
	}
	if len(cols) != 1 {
		return nil, errz.Errorf("inspect JSON: want 1 column, got %d", len(cols))
	}
	if bytes.Equal(bytes.TrimSpace(cols[0]), []byte("null")) {
		return nil, errz.New("inspect JSON: column is null")
	}
	return cols[0], nil
}

// fmtJSON formats v as JSON for a failure message, or as "none" if v is a
// nil pointer or a zero TypeParams, which inspect output omits.
func fmtJSON(v any) string {
	switch v := v.(type) {
	case *sqlz.TypeParams:
		if v.IsZero() {
			return "none"
		}
	case *sqlz.TypeInfo:
		if v == nil {
			return "none"
		}
	}
	// Not HTML-escaped, so that a type such as ARRAY<STRING> shows as
	// written.
	buf := &bytes.Buffer{}
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprintf("%+v (marshal: %v)", v, err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// fmtVal formats v for a failure message: strings quoted, so that an empty
// value is visible, and everything else via its String method if it has one
// (kind.Kind prints as "int", not 3).
func fmtVal(v any) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	return fmt.Sprint(v)
}
