// Package drivertype defines drivertype.Type, which is the type of a driver,
// e.g. "mysql", "postgres", "csv", etc. This is broken out into its own
// package to avoid circular dependencies.
package drivertype

// Type is a driver type, e.g. "mysql", "postgres", "csv", etc.
type Type string

// String returns a log/debug-friendly representation.
func (t Type) String() string {
	return string(t)
}

// None is the zero value of Type.
const None = Type("")

// Driver types.
const (
	// SQLite is for sqlite3.
	SQLite = Type("sqlite3")

	// Rqlite is for rqlite, a distributed relational database built on
	// SQLite. See https://rqlite.io.
	Rqlite = Type("rqlite")

	// DuckDB is for duckdb.
	DuckDB = Type("duckdb")

	// Pg is for Postgres.
	Pg = Type("postgres")

	// MSSQL is for Microsoft SQL Server.
	MSSQL = Type("sqlserver")

	// MySQL is for MySQL and similar DBs such as MariaDB.
	MySQL = Type("mysql")

	// ClickHouse is for ClickHouse.
	ClickHouse = Type("clickhouse")

	// Oracle is for Oracle Database.
	Oracle = Type("oracle")

	// Databricks is for SQL warehouses on Databricks.
	Databricks = Type("databricks")

	// Cassandra is for Apache Cassandra.
	Cassandra = Type("cassandra")

	// BigQuery is for Google BigQuery.
	BigQuery = Type("bigquery")

	// CSV is for Comma-Separated Values.
	CSV = Type("csv")

	// TSV is for Tab-Separated Values.
	TSV = Type("tsv")

	// JSON is for plain-old JSON.
	JSON = Type("json")

	// JSONA is for JSON Array.
	JSONA = Type("jsona")

	// JSONL is for JSON Lines, aka ndjson (newline-delimited).
	JSONL = Type("jsonl")

	// XLSX is for Microsoft Excel spreadsheets.
	XLSX = Type("xlsx")

	// Parquet is for Apache Parquet.
	Parquet = Type("parquet")
)
