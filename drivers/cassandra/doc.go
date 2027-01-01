// Package cassandra implements the sq driver for Apache Cassandra, on top of
// github.com/apache/cassandra-gocql-driver.
//
// CQL can't express most of what SLQ can, so the driver implements
// driver.TableReadPlanner: Cassandra executes the reads that it's good at, and
// sq's scratch database does the rest. By default, the driver refuses a query
// that has to read a whole table, unless it returns every row or only counts them.
// See PlanTableRead and OptAllowFullScan.
//
// sq can query and inspect Cassandra, and insert into existing tables. It
// can't create, alter, copy, truncate or drop tables.
package cassandra
