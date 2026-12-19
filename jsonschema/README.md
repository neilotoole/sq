# JSON Schemas for `sq`

Read `REVISION` to identify this collection. Each entry in `schemacatalog.json` points to
a standalone JSON Schema Draft 2020-12 document. Use the path starting at `cmd/` to
find the corresponding file here. References resolve inside each file.

Run `sq driver ls --json -M` and validate stdout against `cmd/driver/ls.schema.json`.
For `sq inspect @src.table --json -M`, choose `cmd/inspect--table.schema.json`.
For `sq inspect @src --json -M`, choose `cmd/inspect--source.schema.json`.
The overview, dbprops, catalogs and schemata modes use their flag names after
`inspect--`. Check the exit status before validating output.

Use the revision reported by `sq version --json` for the installed binary. Verify
the downloaded `sq-jsonschema.tar` against the release's `checksums.txt`. The
development collection can change between builds.
