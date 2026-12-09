// Package dbxfixture provides the Sakila test fixture for Databricks.
//
// Databricks is hosted only: there is no Docker image to start, as there is
// for the sakiladb containers that back sq's other client/server engines.
// Instead, the first test process of a "go test" invocation that needs
// Sakila builds a private copy of it in the workspace named by envar
// SQ_TEST_SRC__SAKILA_DBX: a Unity Catalog catalog named
// sq_test_run_<host>_<runid>, holding schema "sakila", built from SQL files
// embedded in this package. Later test processes of the same invocation
// reuse that copy, and an age-based sweep removes leftover copies.
//
// The package talks to Databricks only through its REST APIs (Statement
// Execution and Unity Catalog), using the standard library. It does not use
// sq's Databricks driver, so a bug in the driver under test cannot corrupt
// the fixture it is tested against.
//
// The catalog's comment records both ownership and build state. The
// fixture only ever creates or drops catalogs whose names start with
// sq_test_ and whose comment carries its marker. It never rebuilds an
// existing catalog: a stale or abandoned one is an error until it is
// dropped.
package dbxfixture
