package cassandra

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/samber/lo"
	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// The values of the kind column of system_schema.columns.
const (
	kindPartitionKey = "partition_key"
	kindClustering   = "clustering"
	kindStatic       = "static"
)

// schemaKeyspaces are the keyspaces that describe the schema: that of the
// tables on disk, and that of the virtual tables, which report the state of the
// node.
var schemaKeyspaces = []string{"system_schema", virtualSchema}

// virtualSchema is the keyspace that describes the virtual tables. ScyllaDB, and
// Cassandra before 4.0, don't have it.
const virtualSchema = "system_virtual_schema"

// isNoVirtualSchema returns true if err, from a query on the keyspace
// schemaKeyspace, means that the server has no virtual tables.
func isNoVirtualSchema(err error, schemaKeyspace string) bool {
	return schemaKeyspace == virtualSchema && isInvalid(err)
}

// currentSchema returns the keyspace of db's connection, or empty if it has
// none.
func currentSchema(ctx context.Context, db sqlz.DB) (string, error) {
	var keyspace string
	err := db.QueryRowContext(ctx, "current keyspace", currentKeyspace{}).Scan(&keyspace)
	return keyspace, errw(err)
}

// keyspaceOr returns keyspace, or the keyspace of db's connection if it's
// empty. It returns an error if there's neither.
func keyspaceOr(ctx context.Context, db sqlz.DB, keyspace string) (string, error) {
	if keyspace != "" {
		return keyspace, nil
	}
	keyspace, err := currentSchema(ctx, db)
	if err == nil && keyspace == "" {
		err = errz.New("cassandra: the source location has no keyspace")
	}
	return keyspace, err
}

// queryRows runs query and calls scan for each row.
func queryRows(ctx context.Context, db sqlz.DB, scan func(rows *sql.Rows) error, query string, args ...any) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return errw(err)
	}
	defer sqlz.CloseRows(lg.FromContext(ctx), rows)
	for rows.Next() {
		if err = scan(rows); err != nil {
			return errw(err)
		}
	}
	return errw(rows.Err())
}

// listKeyspaces returns the names of the keyspaces, sorted.
func listKeyspaces(ctx context.Context, db sqlz.DB) ([]string, error) {
	var names []string
	for _, schemaKeyspace := range schemaKeyspaces {
		err := queryRows(ctx, db, func(rows *sql.Rows) error {
			var name string
			err := rows.Scan(&name)
			names = append(names, name)
			return err
		}, "SELECT keyspace_name FROM "+schemaKeyspace+".keyspaces")
		if err != nil && !isNoVirtualSchema(err, schemaKeyspace) {
			return nil, err
		}
	}
	slices.Sort(names)
	return names, nil
}

// columnRow is a row of system_schema.columns.
type columnRow struct {
	table     string
	name      string
	typ       string
	kind      string
	direction string // "asc" or "desc" for a clustering column.
	position  int64  // Of a key column in its key.
	isVirtual bool   // True for a column of a virtual table.
}

// loadColumns returns the columns of the tables and views of keyspace, by
// table, or just those of the table tblName if it's non-empty. The columns are
// in the order in which SELECT * returns them.
func loadColumns(ctx context.Context, db sqlz.DB, keyspace, tblName string) (map[string][]*columnRow, error) {
	cols := map[string][]*columnRow{}
	for _, schemaKeyspace := range schemaKeyspaces {
		query := "SELECT table_name, column_name, type, kind, clustering_order, position FROM " +
			schemaKeyspace + ".columns WHERE keyspace_name = ?"
		args := []any{keyspace}
		if tblName != "" {
			query += " AND table_name = ?"
			args = append(args, tblName)
		}
		err := queryRows(ctx, db, func(rows *sql.Rows) error {
			c := &columnRow{isVirtual: schemaKeyspace == virtualSchema}
			err := rows.Scan(&c.table, &c.name, &c.typ, &c.kind, &c.direction, &c.position)
			cols[c.table] = append(cols[c.table], c)
			return err
		}, query, args...)
		if err != nil && !isNoVirtualSchema(err, schemaKeyspace) {
			return nil, err
		}
		if len(cols) > 0 {
			break
		}
	}

	rank := map[string]int{kindPartitionKey: 0, kindClustering: 1, kindStatic: 2}
	rankOf := func(c *columnRow) int {
		if r, ok := rank[c.kind]; ok {
			return r
		}
		return len(rank)
	}
	for _, tblCols := range cols {
		slices.SortFunc(tblCols, func(a, b *columnRow) int {
			return cmp.Or(cmp.Compare(rankOf(a), rankOf(b)), cmp.Compare(a.position, b.position),
				strings.Compare(a.name, b.name))
		})
	}
	return cols, quoteTypes(ctx, db, keyspace, cols)
}

// quoteTypes quotes the type of each column whose type is a user-defined type
// with the name of another type, as typeName does. The server's schema tables
// don't tell the two apart, but the metadata of a statement does.
func quoteTypes(ctx context.Context, db sqlz.DB, keyspace string, tbls map[string][]*columnRow) error {
	udts := map[string]bool{}
	err := queryRows(ctx, db, func(rows *sql.Rows) error {
		var name string
		err := rows.Scan(&name)
		if isTypeName(name) {
			udts[name] = true
		}
		return err
	}, "SELECT type_name FROM system_schema.types WHERE keyspace_name = ?", keyspace)
	if err != nil || len(udts) == 0 {
		return err
	}

	for tbl, cols := range tbls {
		if !slices.ContainsFunc(cols, func(c *columnRow) bool { return udts[c.typ] }) {
			continue
		}
		query := "SELECT * FROM " + tablefq.T{Schema: keyspace, Table: tbl}.Render(stringz.DoubleQuote)
		rows, err := db.QueryContext(ctx, query, describeOnly{})
		if err != nil {
			return errw(err)
		}
		colTypes, err := rows.ColumnTypes()
		sqlz.CloseRows(lg.FromContext(ctx), rows)
		if err != nil {
			return errw(err)
		}
		for _, colType := range colTypes {
			for _, c := range cols {
				if c.name == colType.Name() && udts[c.typ] {
					c.typ = colType.DatabaseTypeName()
				}
			}
		}
	}
	return nil
}

// tableRow is a row of system_schema.tables or system_schema.views.
type tableRow struct {
	name        string
	tableType   string
	dbTableType string
	comment     string
}

// loadTableRows returns the tables and materialized views of keyspace, sorted
// by name, or just the one named tblName if it's non-empty.
func loadTableRows(ctx context.Context, db sqlz.DB, keyspace, tblName string) ([]*tableRow, error) {
	var tbls []*tableRow
	for _, src := range []struct {
		schemaKeyspace, from, nameCol, tableType, dbTableType string
	}{
		{"system_schema", "tables", "table_name", sqlz.TableTypeTable, "TABLE"},
		{"system_schema", "views", "view_name", sqlz.TableTypeMaterializedView, "MATERIALIZED VIEW"},
		{virtualSchema, "tables", "table_name", sqlz.TableTypeTable, "VIRTUAL TABLE"},
	} {
		query := "SELECT " + src.nameCol + ", comment FROM " + src.schemaKeyspace + "." + src.from +
			" WHERE keyspace_name = ?"
		args := []any{keyspace}
		if tblName != "" {
			query += " AND " + src.nameCol + " = ?"
			args = append(args, tblName)
		}
		err := queryRows(ctx, db, func(rows *sql.Rows) error {
			tbl := &tableRow{tableType: src.tableType, dbTableType: src.dbTableType}
			var comment sql.NullString
			err := rows.Scan(&tbl.name, &comment)
			tbl.comment = comment.String
			tbls = append(tbls, tbl)
			return err
		}, query, args...)
		if err != nil && !isNoVirtualSchema(err, src.schemaKeyspace) {
			return nil, err
		}
	}
	slices.SortFunc(tbls, func(a, b *tableRow) int { return strings.Compare(a.name, b.name) })
	return tbls, nil
}

// indexTargetRx matches an index target that isn't a plain column, such as
// "values(tags)".
var indexTargetRx = regexp.MustCompile(`^(?:keys|values|entries|full)\((.*)\)$`)

// indexRow is a row of system_schema.indexes.
type indexRow struct {
	*metadata.Index

	// normalizes is true if the index can find a text value that differs from the
	// one it's asked for, as one that ignores case does.
	normalizes bool
}

// exactIndexOptions are the index options that don't change the values that an
// index finds.
var exactIndexOptions = []string{"target", "class_name", "mode"}

// loadIndexes returns the indexes of the tables of keyspace, by table, or just
// those of the table tblName if it's non-empty.
func loadIndexes(ctx context.Context, db sqlz.DB, keyspace, tblName string) (map[string][]*indexRow, error) {
	query := "SELECT table_name, index_name, options FROM system_schema.indexes WHERE keyspace_name = ?"
	args := []any{keyspace}
	if tblName != "" {
		query += " AND table_name = ?"
		args = append(args, tblName)
	}
	indexes := map[string][]*indexRow{}
	err := queryRows(ctx, db, func(rows *sql.Rows) error {
		idx := &indexRow{Index: &metadata.Index{}}
		var optsJSON string
		if err := rows.Scan(&idx.Table, &idx.Name, &optsJSON); err != nil {
			return err
		}
		var opts map[string]string
		if err := json.Unmarshal([]byte(optsJSON), &opts); err != nil {
			return errz.Wrapf(err, "options of index {%s}", idx.Name)
		}
		target := opts["target"]
		if m := indexTargetRx.FindStringSubmatch(target); m != nil {
			target = m[1]
		}
		if unquoted, ok := strings.CutPrefix(target, `"`); ok {
			target = strings.ReplaceAll(strings.TrimSuffix(unquoted, `"`), `""`, `"`)
		}
		idx.Columns = []string{target}
		idx.Type = indexType(opts["class_name"])
		idx.normalizes = len(lo.OmitByKeys(opts, exactIndexOptions)) > 0
		indexes[idx.Table] = append(indexes[idx.Table], idx)
		return nil
	}, query, args...)
	return indexes, err
}

// indexType returns the type of an index as CREATE INDEX ... USING names it. The
// arg class is the index's Java class, or empty for Cassandra's original type.
func indexType(class string) string {
	class = class[strings.LastIndexByte(class, '.')+1:]
	switch class {
	case "":
		return "legacy_local_table"
	case "StorageAttachedIndex":
		return "sai"
	default:
		return class
	}
}

// newTable returns the metadata of tbl.
func newTable(keyspace string, tbl *tableRow, cols []*columnRow, indexes []*indexRow) *metadata.Table {
	md := &metadata.Table{
		Name:        tbl.name,
		FQName:      keyspace + "." + tbl.name,
		TableType:   tbl.tableType,
		DBTableType: tbl.dbTableType,
		Comment:     tbl.comment,
		RowCount:    -1, // Counting the rows would read the whole table.
		Columns:     make([]*metadata.Column, len(cols)),
		Indexes:     lo.Map(indexes, func(idx *indexRow, _ int) *metadata.Index { return idx.Index }),
		Layout: &metadata.Layout{
			Partitioning: &metadata.Partitioning{Method: metadata.PartitionValue},
		},
	}
	hasStatic := slices.ContainsFunc(cols, func(col *columnRow) bool { return col.kind == kindStatic })
	for i, col := range cols {
		isKey := col.kind == kindPartitionKey || col.kind == kindClustering
		md.Columns[i] = &metadata.Column{
			Name:       col.name,
			Position:   int64(i + 1),
			PrimaryKey: isKey,
			BaseType:   baseType(col.typ),
			ColumnType: col.typ,
			Kind:       kindFromType(col.typ),
			// A partition can have static values and no rows. Reading the table
			// returns it as a row with no clustering columns.
			Nullable: !isKey || (hasStatic && col.kind == kindClustering),
		}
		part := metadata.KeyPart{Column: col.name}
		switch col.kind {
		case kindPartitionKey:
			md.Layout.Partitioning.Keys = append(md.Layout.Partitioning.Keys, &part)
		case kindClustering:
			md.Layout.SortOrder = append(md.Layout.SortOrder,
				&metadata.SortKeyPart{KeyPart: part, Direction: strings.ToLower(col.direction)})
		}
	}
	return md
}

// baseType returns the name of typ without its parameters: "map" for
// "frozen<map<text, int>>".
func baseType(typ string) string {
	if inner, ok := strings.CutPrefix(typ, "frozen<"); ok {
		typ = strings.TrimSuffix(inner, ">")
	}
	base, _, _ := strings.Cut(typ, "<")
	return base
}

// viewDefinition returns the CREATE statement of the materialized view name, or
// "" on a server before Cassandra 4.0, which can't describe it.
func viewDefinition(ctx context.Context, db sqlz.DB, keyspace, name string) (string, error) {
	var def string
	err := queryRows(ctx, db, func(rows *sql.Rows) error {
		var ks, typ, viewName string
		return rows.Scan(&ks, &typ, &viewName, &def)
	}, "DESCRIBE MATERIALIZED VIEW "+stringz.DoubleQuote(keyspace)+"."+stringz.DoubleQuote(name))
	if reqErr, ok := errors.AsType[gocql.RequestError](err); ok && reqErr.Code() == gocql.ErrCodeSyntax {
		return "", nil
	}
	return def, err
}

// getTableMetadata returns the metadata of the table or view tblName of db's
// keyspace.
func getTableMetadata(ctx context.Context, db sqlz.DB, tblName string) (*metadata.Table, error) {
	keyspace, err := keyspaceOr(ctx, db, "")
	if err != nil {
		return nil, err
	}
	tbls, err := loadTables(ctx, db, keyspace, tblName)
	if err != nil {
		return nil, err
	}
	if len(tbls) == 0 {
		return nil, driver.NewNotExistError(errz.Errorf("table {%s} does not exist", tblName), tblName)
	}
	return tbls[0], nil
}

// loadTables returns the metadata of the tables and views of keyspace, or just
// that of tblName if it's non-empty.
func loadTables(ctx context.Context, db sqlz.DB, keyspace, tblName string) ([]*metadata.Table, error) {
	rows, err := loadTableRows(ctx, db, keyspace, tblName)
	if err != nil {
		return nil, err
	}
	cols, err := loadColumns(ctx, db, keyspace, tblName)
	if err != nil {
		return nil, err
	}
	indexes, err := loadIndexes(ctx, db, keyspace, tblName)
	if err != nil {
		return nil, err
	}

	tbls := make([]*metadata.Table, len(rows))
	for i, row := range rows {
		tbls[i] = newTable(keyspace, row, cols[row.name], indexes[row.name])
		if row.tableType == sqlz.TableTypeMaterializedView {
			if tbls[i].ViewDefinition, err = viewDefinition(ctx, db, keyspace, row.name); err != nil {
				return nil, err
			}
		}
		progress.Incr(ctx, 1)
	}
	return tbls, nil
}

// getSourceMetadata returns the metadata of src.
func getSourceMetadata(ctx context.Context, src *source.Source, db sqlz.DB, noSchema bool) (*metadata.Source, error) {
	keyspace, err := keyspaceOr(ctx, db, "")
	if err != nil {
		return nil, err
	}
	keyspaces, err := listKeyspaces(ctx, db)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(keyspaces, keyspace) {
		return nil, driver.NewNotExistError(errz.Errorf("keyspace {%s} does not exist", keyspace), "")
	}

	md := &metadata.Source{
		Handle:          src.Handle,
		Location:        src.Location,
		SecretsResolved: src.SecretsResolved,
		Name:            keyspace,
		FQName:          keyspace,
		Schema:          keyspace,
		Driver:          Type,
		DBDriver:        Type,
	}
	if u, urlErr := url.Parse(src.Location); urlErr == nil && u.User != nil {
		md.User = u.User.Username()
	}
	if md.DBVersion, err = releaseVersion(ctx, db); err != nil {
		return nil, err
	}
	md.DBProduct = productName + " " + md.DBVersion
	if md.DBSemver, err = parseSemver(md.DBVersion); err != nil {
		lg.FromContext(ctx).Warn("Could not parse server version", lga.Err, err, lga.Version, md.DBVersion)
	}
	if md.DBProperties, err = getDBProperties(ctx, db); err != nil {
		return nil, err
	}
	if cluster, ok := md.DBProperties["cluster_name"].(string); ok {
		md.Catalog = cluster
	}
	if noSchema {
		return md, nil
	}

	if md.Tables, err = loadTables(ctx, db, keyspace, ""); err != nil {
		return nil, err
	}
	for _, tbl := range md.Tables {
		if tbl.TableType == sqlz.TableTypeMaterializedView {
			md.ViewCount++
		} else {
			md.TableCount++
		}
	}
	return md, nil
}

// getDBProperties returns properties of the cluster and of the keyspace.
func getDBProperties(ctx context.Context, db sqlz.DB) (map[string]any, error) {
	const query = "SELECT cluster_name, data_center, rack, release_version, cql_version, native_protocol_version, " +
		"partitioner FROM system.local"
	props := map[string]any{}
	err := queryRows(ctx, db, func(rows *sql.Rows) error {
		names, err := rows.Columns()
		if err != nil {
			return err
		}
		vals := make([]sql.NullString, len(names))
		dest := make([]any, len(names))
		for i := range vals {
			dest[i] = &vals[i]
		}
		err = rows.Scan(dest...)
		for i, name := range names {
			props[name] = vals[i].String
		}
		return err
	}, query)
	if err != nil {
		return nil, err
	}

	keyspace, err := currentSchema(ctx, db)
	if err != nil || keyspace == "" {
		return props, err
	}
	err = queryRows(ctx, db, func(rows *sql.Rows) error {
		var durable bool
		var replicationJSON string
		if scanErr := rows.Scan(&durable, &replicationJSON); scanErr != nil {
			return scanErr
		}
		var replication map[string]any
		if jsonErr := json.Unmarshal([]byte(replicationJSON), &replication); jsonErr != nil {
			return errz.Err(jsonErr)
		}
		props["durable_writes"] = durable
		props["replication"] = replication
		return nil
	}, "SELECT durable_writes, replication FROM system_schema.keyspaces WHERE keyspace_name = ?", keyspace)
	return props, err
}

// releaseVersion returns the version of the server, such as "5.0.9".
func releaseVersion(ctx context.Context, db sqlz.DB) (string, error) {
	var version string
	err := db.QueryRowContext(ctx, "SELECT release_version FROM system.local").Scan(&version)
	return version, errw(err)
}

// versionRx matches the numbers at the start of a version, such as "5.0-rc1".
var versionRx = regexp.MustCompile(`^\d+(?:\.\d+){0,2}`)

// parseSemver returns the canonical semver of a Cassandra version.
func parseSemver(version string) (string, error) {
	v := semver.Canonical("v" + versionRx.FindString(version))
	if v == "" {
		return "", errz.Errorf("cassandra: invalid server version {%s}", version)
	}
	return v, nil
}
