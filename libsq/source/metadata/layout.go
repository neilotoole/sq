package metadata

import "encoding/json"

// Sort directions, the values of [SortKeyPart.Direction].
const (
	SortAsc  = "asc"
	SortDesc = "desc"
)

// Null placements, the values of [SortKeyPart.Nulls].
const (
	NullsFirst = "first"
	NullsLast  = "last"
)

// Partitioning methods, the values of [Partitioning.Method].
const (
	// PartitionRange is range partitioning: each partition holds a range of
	// key values. Oracle INTERVAL partitioning is reported as range too.
	PartitionRange = "range"

	// PartitionList is list partitioning: each partition holds a list of
	// key values.
	PartitionList = "list"

	// PartitionHash is hash partitioning: a hash of the key picks the
	// partition.
	PartitionHash = "hash"

	// PartitionKey is MySQL KEY partitioning, which hashes the key with the
	// server's own hash function.
	PartitionKey = "key"

	// PartitionValue is partitioning with one partition per distinct value of
	// the key, as ClickHouse does. Iceberg and Hive call this identity
	// partitioning.
	PartitionValue = "value"
)

// Layout describes how the database arranges a table's rows: which rows go
// where, and in what order. Its values are normalized, so they compare across
// databases. Where and how the database keeps the bytes (engine, tablespace,
// compression) is not part of Layout.
//
// A table that has neither a sort order nor partitioning has a nil Layout.
type Layout struct { //nolint:govet // field alignment
	// SortOrder is the order the database keeps the table's rows in, such as
	// a ClickHouse sorting key, in key order. It's empty when the database
	// keeps the rows in no particular order.
	SortOrder []*SortKeyPart `json:"sort_order,omitempty" yaml:"sort_order,omitempty"`

	// Partitioning is how the table is split into partitions. It's nil when
	// the table isn't partitioned.
	Partitioning *Partitioning `json:"partitioning,omitempty" yaml:"partitioning,omitempty"`
}

// Clone returns a deep copy of l. If l is nil, nil is returned.
func (l *Layout) Clone() *Layout {
	if l == nil {
		return nil
	}
	c := &Layout{Partitioning: l.Partitioning.Clone()}
	if l.SortOrder != nil {
		c.SortOrder = make([]*SortKeyPart, len(l.SortOrder))
		for i, p := range l.SortOrder {
			c.SortOrder[i] = p.Clone()
		}
	}
	return c
}

// String returns a log/debug friendly representation.
func (l *Layout) String() string {
	bytes, _ := json.Marshal(l)
	return string(bytes)
}

// Partitioning describes how a table is split into partitions.
type Partitioning struct { //nolint:govet // field alignment
	// Method is how rows are assigned to partitions: one of [PartitionRange],
	// [PartitionList], [PartitionHash], [PartitionKey] or [PartitionValue].
	Method string `json:"method" yaml:"method"`

	// Count is the number of partitions, where the database fixes it, as it
	// does for hash partitioning. It's zero otherwise.
	Count int `json:"count,omitempty" yaml:"count,omitempty"`

	// Keys are the partition key positions, in key order.
	Keys []*KeyPart `json:"keys" yaml:"keys"`

	// Subpartitioning is how each partition is split again, for composite
	// partitioning. It's nil when partitions aren't split.
	Subpartitioning *Partitioning `json:"subpartitioning,omitempty" yaml:"subpartitioning,omitempty"`
}

// Clone returns a deep copy of p. If p is nil, nil is returned.
func (p *Partitioning) Clone() *Partitioning {
	if p == nil {
		return nil
	}
	c := &Partitioning{
		Method:          p.Method,
		Count:           p.Count,
		Subpartitioning: p.Subpartitioning.Clone(),
	}
	if p.Keys != nil {
		c.Keys = make([]*KeyPart, len(p.Keys))
		for i, k := range p.Keys {
			c.Keys[i] = k.Clone()
		}
	}
	return c
}

// KeyPart is one position of a key, such as a partition key: either a plain
// column, or an expression. Exactly one of Column and Expr is set.
type KeyPart struct {
	// Column is the column name, when the key position is a plain column.
	Column string `json:"column,omitempty" yaml:"column,omitempty"`

	// Expr is the expression text, as the database reports it, when the key
	// position is an expression, such as toYYYYMM(ts). It's not comparable
	// across databases.
	Expr string `json:"expr,omitempty" yaml:"expr,omitempty"`
}

// Clone returns a copy of k. If k is nil, nil is returned.
func (k *KeyPart) Clone() *KeyPart {
	if k == nil {
		return nil
	}
	c := *k
	return &c
}

// SortKeyPart is one position of a sort order: a [KeyPart], with its
// direction.
type SortKeyPart struct {
	KeyPart `yaml:",inline"`

	// Direction is [SortAsc] or [SortDesc]. It's always set.
	Direction string `json:"direction" yaml:"direction"`

	// Nulls is where nulls sort, [NullsFirst] or [NullsLast], when the
	// database reports it. It's empty otherwise.
	Nulls string `json:"nulls,omitempty" yaml:"nulls,omitempty"`
}

// Clone returns a copy of p. If p is nil, nil is returned.
func (p *SortKeyPart) Clone() *SortKeyPart {
	if p == nil {
		return nil
	}
	c := *p
	return &c
}
