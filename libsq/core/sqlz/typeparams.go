package sqlz

// TypeParams holds the parts of a SQL column type that sq reports as fields:
// the parameters and modifiers of a type such as NUMBER(5,2) or tinyint
// unsigned. It is a fuller form of the Length and DecimalSize methods of
// sql.ColumnType. Source metadata, query result metadata and DDL can all use
// it.
//
// A numeric field is nil when the catalog records no value for it; a value of
// 0 is a real value and is kept. A field that holds a *TypeParams is tagged
// omitzero, so a TypeParams with nothing set is omitted from output, whether
// it is nil or empty.
//
// See #1365.
type TypeParams struct { //nolint:govet // field alignment; field order is output key order
	// Length is the maximum length of a character, binary or bit-string type,
	// in the type's unit, as in varchar(16), VARCHAR2(45) or bit(64).
	Length *int64 `json:"length,omitempty" yaml:"length,omitempty"`

	// LengthMax is true when the length is declared with the engine's
	// maximum keyword, as in varchar(max) or varbinary(max).
	LengthMax bool `json:"length_max,omitempty" yaml:"length_max,omitempty"`

	// Precision is the numeric precision (total digits), as in decimal(5,2).
	Precision *int64 `json:"precision,omitempty" yaml:"precision,omitempty"`

	// PrecisionMax is true when the precision is declared with the engine's
	// maximum keyword, as in NUMBER(*,0).
	PrecisionMax bool `json:"precision_max,omitempty" yaml:"precision_max,omitempty"`

	// Scale is the numeric scale (digits after the decimal point), as in
	// decimal(5,2). It may be negative, as in NUMBER(5,-2).
	Scale *int64 `json:"scale,omitempty" yaml:"scale,omitempty"`

	// DisplayWidth is the MySQL integer display width, as in tinyint(1). It
	// doesn't affect storage.
	DisplayWidth *int64 `json:"display_width,omitempty" yaml:"display_width,omitempty"`

	// DatetimePrecision is the number of fractional-second digits of a time
	// type, as in timestamp(3), datetime2(7) or DateTime64(3).
	DatetimePrecision *int64 `json:"datetime_precision,omitempty" yaml:"datetime_precision,omitempty"`

	// BinaryPrecision is the precision in binary bits, for Oracle FLOAT only,
	// as in FLOAT(126).
	BinaryPrecision *int64 `json:"binary_precision,omitempty" yaml:"binary_precision,omitempty"`

	// Unsigned is the MySQL UNSIGNED modifier, as in tinyint unsigned.
	Unsigned bool `json:"unsigned,omitempty" yaml:"unsigned,omitempty"`

	// Zerofill is the MySQL ZEROFILL modifier, as in int(5) unsigned zerofill.
	Zerofill bool `json:"zerofill,omitempty" yaml:"zerofill,omitempty"`

	// LowCardinality is the ClickHouse LowCardinality(...) wrapper, as in
	// LowCardinality(String).
	LowCardinality bool `json:"low_cardinality,omitempty" yaml:"low_cardinality,omitempty"`

	// LengthUnit is the length unit written in the type. For Oracle it is
	// "char", set only for character semantics, as in VARCHAR2(45 CHAR).
	LengthUnit string `json:"length_unit,omitempty" yaml:"length_unit,omitempty"`

	// TimeZone describes a clause or named argument in the declared type.
	//nolint:revive // revive doesn't recognize yaml omitzero yet
	TimeZone TimeZone `json:"time_zone,omitzero" yaml:"time_zone,omitzero"`
}

// TimeZone describes the time zone part of a SQL type declaration. When
// present it holds exactly one of Clause and Name. Its zero value is omitted,
// including for Postgres TIME and TIMESTAMP WITHOUT TIME ZONE.
type TimeZone struct {
	// Clause is "with_time_zone" or "with_local_time_zone".
	Clause string `json:"clause,omitempty" yaml:"clause,omitempty"`

	// Name is the case-preserved zone name in a ClickHouse DateTime or
	// DateTime64 argument, without the SQL quotes.
	Name string `json:"name,omitempty" yaml:"name,omitempty"`
}

// Values of TimeZone.Clause.
const (
	WithTimeZone      = "with_time_zone"
	WithLocalTimeZone = "with_local_time_zone"
)

// Clone returns a deep copy of p, with each pointer field newly allocated.
// If p is nil, nil is returned.
func (p *TypeParams) Clone() *TypeParams {
	if p == nil {
		return nil
	}

	c := *p
	c.Length = cloneInt64(p.Length)
	c.Precision = cloneInt64(p.Precision)
	c.Scale = cloneInt64(p.Scale)
	c.DisplayWidth = cloneInt64(p.DisplayWidth)
	c.DatetimePrecision = cloneInt64(p.DatetimePrecision)
	c.BinaryPrecision = cloneInt64(p.BinaryPrecision)
	return &c
}

// IsZero reports whether p is nil or has no field set. The omitzero struct
// tag option calls it, so an empty TypeParams is omitted from output.
func (p *TypeParams) IsZero() bool {
	return p == nil || *p == TypeParams{}
}

// TypeInfo describes a built-in type by its base type, column type and type
// parameters. It is the underlying built-in type of a user-defined type, such
// as a Postgres domain or a SQL Server alias type. The fields have the same
// meaning as the same-named fields of metadata.Column.
//
// See #1365.
type TypeInfo struct { //nolint:govet // field alignment; field order is output key order
	// BaseType is the engine's bare type name, with no parameters or
	// modifiers.
	BaseType string `json:"base_type" yaml:"base_type"`

	// ColumnType is the type as a native type expression the engine accepts
	// in CREATE TABLE.
	ColumnType string `json:"column_type" yaml:"column_type"`

	// TypeParams holds the type's parameters and modifiers; nil or empty when
	// there are none, and omitted from output then.
	//nolint:revive // revive doesn't recognize yaml omitzero yet
	TypeParams *TypeParams `json:"type_params,omitzero" yaml:"type_params,omitzero"`
}

// Clone returns a deep copy of i. If i is nil, nil is returned.
func (i *TypeInfo) Clone() *TypeInfo {
	if i == nil {
		return nil
	}

	return &TypeInfo{
		BaseType:   i.BaseType,
		ColumnType: i.ColumnType,
		TypeParams: i.TypeParams.Clone(),
	}
}

func cloneInt64(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}
