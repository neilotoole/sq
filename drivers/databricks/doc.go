// Package databricks implements sq's Databricks SQL driver (gh698), on top of
// github.com/databricks/databricks-sql-go. The driver is an early alpha: it
// is read-only, and supports querying tables and inspecting a source or a
// table. Every write method returns an error wrapping errors.ErrUnsupported.
//
// The package also holds the plumbing test, which checks the Databricks Sakila
// fixture built by package dbxfixture, querying through the fixture's REST
// client.
package databricks
