// Package bqfixture provides the Sakila test fixture for BigQuery.
//
// BigQuery is hosted only: there is no Docker image to start, as there is for
// the sakiladb containers that back most of sq's other client/server engines.
// Instead, the first test process of a "go test" invocation that needs Sakila
// builds a private copy of it, in a dataset of the project that envar
// SQ_TEST_SRC__SAKILA_BQ names. The invocation's other processes reuse it. The
// envar has one of these forms, each with sq's optional params billing_project
// and credentials_file:
//
//	bigquery://<project>                     A run dataset, sq_test_run_<host>_<runid>.
//	bigquery://<project>/sq_test_run_<id>    A run dataset with a given name, for CI.
//	bigquery://<project>/sq_test_dev_<name>  A pinned dataset, reused by later runs.
//
// The machine's default Google login is never used. The login comes from the
// location's credentials_file, or else from the file that envar
// GOOGLE_APPLICATION_CREDENTIALS names.
//
// The package uses Google's client, not sq's BigQuery driver, so a bug in the
// driver under test can't corrupt the fixture it's tested against.
//
// Each dataset has the label sq_test_fixture, whose value records the state of
// the build. A dataset is deleted only if its name starts with sq_test_ and it
// has the label. The tables of a run dataset expire after 24 hours, and a later
// build deletes the empty dataset. An existing dataset is never rebuilt: if its
// build failed, or used different Sakila files, using it is an error until it
// is dropped. Command cmd/bqfixture drops datasets.
package bqfixture
