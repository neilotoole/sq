// Package bigquery implements sq's driver for Google BigQuery (gh85), on top of
// cloud.google.com/go/bigquery. The driver is in beta.
//
// A project is a catalog, and a dataset is a schema. The package has its own
// database/sql adapter over Google's client: see connector, conn and rows.
// Whatever needs the client itself, such as the metadata API, reaches it from a
// *sql.DB or *sql.Conn through withConnector.
package bigquery
