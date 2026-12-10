// Package databricks implements sq's Databricks SQL driver (gh698), on top of
// github.com/databricks/databricks-sql-go. The driver is in beta, and is
// read-only: sq can query, inspect, diff and export Databricks data, and sq
// sql runs any statement, but sq refuses its other writes to a Databricks
// source with an error wrapping errors.ErrUnsupported, before they reach the
// driver.
//
// The package also holds the plumbing test, which checks the Databricks Sakila
// fixture built by package dbxfixture, querying through the fixture's REST
// client.
package databricks
