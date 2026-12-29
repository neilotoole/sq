package diff

import (
	"fmt"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// renderSourceMeta2YAML returns a YAML rendering of metadata.Source.
// Tables and database properties are compared separately. The location is redacted.
func renderSourceMeta2YAML(sm *metadata.Source) (string, error) {
	if sm == nil {
		return "", nil
	}

	// sourceMeta holds values of metadata.Source in the structure
	// that diff wants.
	type sourceMeta struct { //nolint:govet // YAML output ordering matters more than 8 bytes.
		Handle     string            `json:"handle" yaml:"handle"`
		Location   string            `json:"location" yaml:"location"`
		Name       string            `json:"name" yaml:"name"`
		FQName     string            `json:"name_fq" yaml:"name_fq"`
		Schema     string            `json:"schema,omitempty" yaml:"schema,omitempty"`
		Catalog    string            `json:"catalog,omitempty" yaml:"catalog,omitempty"`
		Driver     drivertype.Type   `json:"driver" yaml:"driver"`
		DBDriver   drivertype.Type   `json:"db_driver" yaml:"db_driver"`
		DBProduct  string            `json:"db_product" yaml:"db_product"`
		DBVersion  string            `json:"db_version" yaml:"db_version"`
		DBSemver   string            `json:"db_semver,omitempty" yaml:"db_semver,omitempty"`
		DBDialect  *metadata.Dialect `json:"db_dialect,omitempty" yaml:"db_dialect,omitempty"`
		User       string            `json:"user,omitempty" yaml:"user,omitempty"`
		Size       *int64            `json:"size,omitempty" yaml:"size,omitempty"`
		TableCount int64             `json:"table_count" yaml:"table_count"`
		ViewCount  int64             `json:"view_count" yaml:"view_count"`
	}

	smr := &sourceMeta{
		Handle:     sm.Handle,
		Location:   sm.Location.Display(),
		Name:       sm.Name,
		FQName:     sm.FQName,
		Schema:     sm.Schema,
		Catalog:    sm.Catalog,
		Driver:     sm.Driver,
		DBDriver:   sm.DBDriver,
		DBProduct:  sm.DBProduct,
		DBVersion:  sm.DBVersion,
		DBSemver:   sm.DBSemver,
		DBDialect:  sm.DBDialect,
		User:       sm.User,
		Size:       sm.Size,
		TableCount: sm.TableCount,
		ViewCount:  sm.ViewCount,
	}

	b, err := ioz.MarshalYAML(smr)
	if err != nil {
		return "", err
	}

	return string(b), nil
}

// renderTableMetaPair2YAML returns the YAML renderings of md1 and md2, the
// two sides of a table diff, as by [renderTableMeta2YAML]. Row counts are
// shown only if showRowCounts is true and neither side's count is unknown
// (-1, see [metadata.Table.RowCount]). This is decided for the pair, so that
// an unknown count on one side doesn't show as a difference. A nil table,
// one that's absent from its source, has no count to consider.
func renderTableMetaPair2YAML(showRowCounts bool, md1, md2 *metadata.Table) (body1, body2 string, err error) {
	if (md1 != nil && md1.RowCount < 0) || (md2 != nil && md2.RowCount < 0) {
		showRowCounts = false
	}

	if body1, err = renderTableMeta2YAML(showRowCounts, md1); err != nil {
		return "", "", err
	}
	if body2, err = renderTableMeta2YAML(showRowCounts, md2); err != nil {
		return "", "", err
	}
	return body1, body2, nil
}

// renderRowCountPair2YAML returns YAML renderings of only the row counts of md1
// and md2, the metadata of td1 and td2. A nil table, one that's absent from its
// source, renders as empty, so that it differs from an empty table. If either
// count is unknown (-1, see [metadata.Table.RowCount]), an error is returned:
// there's nothing to compare, and the diff mustn't pass as finding no
// differences.
func renderRowCountPair2YAML(td1, td2 source.Table, md1, md2 *metadata.Table) (body1, body2 string, err error) {
	if body1, err = renderRowCount2YAML(td1, md1); err != nil {
		return "", "", err
	}
	if body2, err = renderRowCount2YAML(td2, md2); err != nil {
		return "", "", err
	}
	return body1, body2, nil
}

// renderRowCount2YAML renders one side for [renderRowCountPair2YAML].
func renderRowCount2YAML(td source.Table, md *metadata.Table) (string, error) {
	switch {
	case md == nil:
		return "", nil
	case md.RowCount < 0:
		return "", errz.Errorf("row count is unknown for table %s", td)
	default:
		return fmt.Sprintf("row_count: %d\n", md.RowCount), nil
	}
}

// renderTableMeta2YAML returns a YAML rendering of metadata.Table.
// The returned YAML is subtly different from that
// returned by yamlw.NewSourceWriter. For example, it
// adds a "column_count" field.
func renderTableMeta2YAML(showRowCounts bool, tm *metadata.Table) (string, error) {
	if tm == nil {
		return "", nil
	}

	// tableMeta hosts values of metadata.Table in the
	// structure that diff wants.
	//nolint:govet // field alignment
	type tableMeta struct {
		Name        string `json:"name" yaml:"name"`
		FQName      string `json:"name_fq,omitempty" yaml:"name_fq,omitempty"`
		TableType   string `json:"table_type,omitempty" yaml:"table_type,omitempty"`
		DBTableType string `json:"table_type_db,omitempty" yaml:"table_type_db,omitempty"`
		// RowCount is a pointer, because its display is controlled
		// by a variable.
		RowCount         *int64                      `json:"row_count,omitempty" yaml:"row_count,omitempty"`
		Size             *int64                      `json:"size,omitempty" yaml:"size,omitempty"`
		Comment          string                      `json:"comment,omitempty" yaml:"comment,omitempty"`
		ColumnCount      int64                       `json:"column_count" yaml:"column_count"`
		Columns          []*metadata.Column          `json:"columns" yaml:"columns"`
		CheckConstraints []*metadata.CheckConstraint `json:"check_constraints,omitempty" yaml:"check_constraints,omitempty"`
		Triggers         []*metadata.Trigger         `json:"triggers,omitempty" yaml:"triggers,omitempty"`
		ViewDefinition   string                      `json:"view_definition,omitempty" yaml:"view_definition,omitempty"`
		// Error and Definition are set only for a table that couldn't be read.
		// Without them, any two such tables would compare as equal.
		Error      string `json:"error,omitempty" yaml:"error,omitempty"`
		Definition string `json:"definition,omitempty" yaml:"definition,omitempty"`
	}

	tmr := &tableMeta{
		Name:        tm.Name,
		FQName:      tm.FQName,
		TableType:   tm.TableType,
		DBTableType: tm.DBTableType,
		// TODO: Printing of Size should be controlled by a param,
		// e.g. "show-volatile-fields". Until then, we omit it.
		Size:             nil,
		Comment:          tm.Comment,
		ColumnCount:      int64(len(tm.Columns)),
		Columns:          tm.Columns,
		CheckConstraints: tm.CheckConstraints,
		Triggers:         tm.Triggers,
		ViewDefinition:   tm.ViewDefinition,
		Error:            tm.Error,
		Definition:       tm.Definition,
	}

	if showRowCounts {
		tmr.RowCount = &tm.RowCount
	}

	b, err := ioz.MarshalYAML(tmr)
	if err != nil {
		return "", err
	}

	return string(b), nil
}

// renderDBProperties2YAML returns a YAML rendering of db properties.
func renderDBProperties2YAML(props map[string]any) (string, error) {
	if len(props) == 0 {
		return "", nil
	}

	b, err := ioz.MarshalYAML(props)
	if err != nil {
		return "", err
	}

	return string(b), nil
}
