// Package databricks implements sq's Databricks SQL driver (gh698), on top of
// github.com/databricks/databricks-sql-go. The driver is in beta. sq can
// query, inspect, diff and export Databricks data, and write to it: --insert,
// and "sq tbl" copy, truncate and drop. sq's writes to Databricks run
// without a transaction (the dialect's TxSupport is dialect.TxNone). The
// driver doesn't support AlterTableColumnKinds.
//
// The package also holds the plumbing test, which checks the Databricks Sakila
// fixture built by package dbxfixture, querying through the fixture's REST
// client.
package databricks
