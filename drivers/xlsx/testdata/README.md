This directory contains various Excel files for testing.

- `sakila.xlsx` is a full dump of Sakila.
- `sakila_subset.xlsx` is a subset of `sakila.xlsx` for faster testing. It
   contains only these sheets/tables: `actor`, `category`, `film`, `film_actor`, `language`.
- `sakila_noheader.xlsx` is the same as `sakila.xlsx`, but without the header
    row in each sheet.
- `test_invalid.xlsx` is a bad xlsx file that should fail to load.
- `test_header.xlsx` and `test_noheader.xlsx` exist to verify handling of
    table headers.
- `test_header_xlsx` is `test_header.xlsx` but without a file extension, to verify type detection.
- Various other files may exist to test specific issues.

The three Sakila workbooks (`sakila.xlsx`, `sakila_subset.xlsx`, `sakila_noheader.xlsx`) are
regenerated from the canonical SQLite fixture (`drivers/sqlite3/testdata/sakila.db`) by the `genxlsx`
tool — run `go run ./drivers/xlsx/internal/genxlsx` from the repo root. Their data is byte-faithful to
the original MySQL Sakila (restored accents, real `address.phone`, original 2006 timestamps).

The Excel format variants under `file_formats/` (`sakila.xlsx`, `.xlam`, `.xlsm`, `.xltm`, `.xltx`
and `.strict_openxml.xlsx`) exist to exercise format detection. Each was saved by Microsoft Excel,
and excelize can't write most of those formats, so `genxlsx` edits them in place rather than
rebuilding them. It trims each file to the `actor` sheet and rewrites that sheet's data from the
SQLite fixture, keeping everything else Excel wrote: the workbook content type, the Strict OOXML
namespaces, theme, styles and document properties. `TestFileFormatsContentType` checks that each file
keeps its format. sq doesn't support `sakila.xls` or `sakila.xlsb` (the test only checks that they
fail to open), and they are left as-is.
