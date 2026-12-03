# CHANGELOG

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/), and this project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Breaking changes are annotated with ☢️, and alpha/beta features with 🐥.

> [!NOTE]
> Sometimes this `CHANGELOG.md` has gaps between versions, e.g. `v0.18.0` to `v0.18.2`. This
> typically means that there was some CI/tooling mishap. Ignore those gaps.

## [v0.56.0] - 2026-12-02

### Added

- [#1369], [#1409], [#1421], [#1423]: More engine versions are tested:
  [Oracle](https://sq.io/docs/drivers/oracle#supported-versions) 21c as well as 26ai; MariaDB 10.11,
  11.8 and 12, via the [MySQL](https://sq.io/docs/drivers/mysql#supported-versions) driver;
  [SQL Server](https://sq.io/docs/drivers/sqlserver) 2017 as well as 2019 and 2022; and
  [ClickHouse](https://sq.io/docs/drivers/clickhouse) 25.8, 26.3, 26.8 and 26.11.
- [#1007]: The `sq` container image is now also published to Docker Hub as
  [`neilotoole/sq`](https://hub.docker.com/r/neilotoole/sq), alongside
  [`ghcr.io/neilotoole/sq`](https://github.com/neilotoole/sq/pkgs/container/sq). The image now ships
  with SLSA build provenance and an SPDX SBOM.

### Changed

- ☢️ [#1409]: The ClickHouse driver now requires ClickHouse 25.8 or later. It was documented as
  supporting v25+, but 25.3 and earlier lack the `UPDATE` statement the driver uses.
- [#1151]: Opening a [DuckDB](https://sq.io/docs/drivers/duckdb#extensions) source is much faster
  and no longer needs network access, because extensions not built into `sq` now load on first
  use.
- [#1416]: An invalid option value in the config file, such as `conn.open-timeout: 10x`, no longer
  stops every `sq` command from running. The value is ignored, a warning is logged, and the
  option's default is used. A command that saves the config, such as
  [`sq add`](https://sq.io/docs/cmd/add), still fails until the value is corrected, for example
  with [`sq config set`](https://sq.io/docs/cmd/config-set).
- [#1285]: The legacy `neilotoole/sq` Homebrew tap is retired. Anyone who installed `sq` from that
  tap is moved to the [homebrew-core formula](https://formulae.brew.sh/formula/sq)
  (`brew install sq`) on their next `brew update`. Homebrew no longer builds bottles for Intel Macs,
  so `brew install sq` builds from source there. To skip the build, download the `macos-amd64`
  binary from [GitHub releases](https://github.com/neilotoole/sq/releases).
- ☢️ [#1435]: `sq` is now built with Go 1.27, which picks up fixes for several vulnerabilities in
  the Go standard library. Go 1.27 only officially supports macOS 13 Ventura and later. `sq` might
  keep working on older macOS versions, but no promises.
- [#1235]: [`sq version -v`](https://sq.io/docs/cmd/version) makes a newer release stand out, if one
  is available. (🫡: [@drluckyspin](https://github.com/drluckyspin))

### Fixed

- ☢️ [#1422], [#1423], [#1428]: [`sq inspect`](https://sq.io/docs/inspect) output for MariaDB has
  changed, so anything that relies on the old output may need updating. A nullable column with no
  declared default now has no default value, as on MySQL. It was reported with a default of `NULL`.
  - Foreign keys and `CHECK` constraints could also be wrong or duplicated.
  - On MySQL too, inspect of a whole source failed if a table had a `UNIQUE` key and a foreign key
    of the same name.
- ☢️ [#1286], [#1287], [#1369]: `sq inspect` output for Oracle has changed, so anything that relies
  on the old output may need updating. Column types now match the declaration (`TIMESTAMP(6)`, not
  `TIMESTAMP(6)(11)`), and `base_type` is populated, where it was always empty.
  (🫡: [@mvanhorn](https://github.com/mvanhorn))
  - Multi-row [`--insert`](https://sq.io/docs/output#insert) no longer fails with `ORA-00933` on
    versions before 23ai.
- [#1409]: ClickHouse fixes. `sq inspect` missed or truncated some `CHECK` constraints, and the
  `istartswith` and `iendswith` functions failed on 25.8.
- [#1300], [#1311]: SQLite fixes. `sq inspect` resolves a table name case-insensitively, as a query
  does, and includes virtual tables such as FTS5 in the table count.
  (🫡: [@mvanhorn](https://github.com/mvanhorn))
- [#1392], [#1420]: Two ingest bugs could make every query of a source fail with a scan error: an
  Excel sheet with blank rows above its header row, and a JSON file containing an integer too large
  for 64 bits. (🫡: [@dmitriybabichev](https://github.com/dmitriybabichev))
  - A source already ingested by an earlier version of `sq` stays affected until its cached ingest
    is cleared with [`sq cache clear @handle`](https://sq.io/docs/cmd/cache-clear).
- [#1375], [#1386], [#1414], [#1434]: CSV and TSV fixes. A UTF-8 byte order mark, as written by
  Excel's "CSV UTF-8" export, no longer corrupts the first column name. An empty file reports
  `has no data` instead of panicking. A header-only file ingests as an empty table. On Windows and
  in the `sq` container image, `sq add` of a small TSV file no longer fails with
  `unable to determine driver type`. (🫡: [@dmitriybabichev](https://github.com/dmitriybabichev),
  [@56steve](https://github.com/56steve))
- [#1220]: A source location's inline password could be written to the debug log in cleartext, for
  some ClickHouse, SQLite and DuckDB sources.
- [#1416]: Edge cases of [`ingest.sample-size`](https://sq.io/docs/config#ingestsample-size) no
  longer cause mistyped columns, `no records` errors or panics. A header row and blank Excel rows
  no longer count toward the sample, and `sq config set` rejects a value below 1.
- [#1225]: A malformed selector inside `order_by()` is now reported, instead of being silently
  dropped and the query running unordered. (🫡: [@no-hup](https://github.com/no-hup))
- [#1165], [#1209]: A duration option set on a source, such as `conn.max-idle-time`, was silently
  ignored once `sq` reloaded its config. (🫡: [@no-hup](https://github.com/no-hup))

## [v0.55.0] - 2026-09-09

### Added

- [#986]: [`sq driver ls`](https://sq.io/docs/cmd/driver-ls) with `-j` / `-y` now reports an
  `is_embedded_sql` field for each driver, `true` for the in-process SQL drivers (SQLite, DuckDB)
  and `false` for the networked engines (including rqlite, which is SQLite-backed but reached over
  HTTP) and non-SQL drivers.

### Changed

- ☢️ [#1136]: In JSON output, a backspace or form feed inside a string value is now written using
  its two-character short escape instead of the six-character numeric escape. This aligns `sq` with
  the behavior of `encoding/json` since [Go 1.22](https://go.dev/doc/go1.22#encoding/json). Both
  spellings decode to the same string, so anything that parses `sq`'s JSON is unaffected, and only
  output containing one of those two characters changes at all. Stored fixtures, golden files or
  checksums that compare `sq`'s JSON byte-for-byte may need regenerating.

### Fixed

- [#975]: A join across two sources could fail with `database is locked` when large tables were
  copied into the temporary join database.
- [#1017]: A canceled or failed table copy or ingest could commit a partially-written table instead
  of rolling back.
- [#976], [#994]: The DuckDB driver now correctly quotes table, column, and schema names that
  contain a double quote (e.g. a `we"ird` table created from a CSV header), completing the
  identifier-quoting fix [#821] applied to SQLite and rqlite.
- [#968]: Aligned the SQLite and DuckDB Sakila test fixtures with the canonical schema used by the
  other drivers.

[#8]: https://github.com/neilotoole/sq/issues/8
[#12]: https://github.com/neilotoole/sq/issues/12
[#15]: https://github.com/neilotoole/sq/issues/15
[#24]: https://github.com/neilotoole/sq/issues/24
[#89]: https://github.com/neilotoole/sq/pull/89
[#91]: https://github.com/neilotoole/sq/pull/91
[#95]: https://github.com/neilotoole/sq/issues/93
[#98]: https://github.com/neilotoole/sq/issues/98
[#99]: https://github.com/neilotoole/sq/issues/99
[#123]: https://github.com/neilotoole/sq/issues/123
[#142]: https://github.com/neilotoole/sq/issues/142
[#144]: https://github.com/neilotoole/sq/issues/144
[#151]: https://github.com/neilotoole/sq/issues/151
[#153]: https://github.com/neilotoole/sq/issues/153
[#155]: https://github.com/neilotoole/sq/issues/155
[#157]: https://github.com/neilotoole/sq/issues/157
[#158]: https://github.com/neilotoole/sq/issues/158
[#160]: https://github.com/neilotoole/sq/issues/160
[#162]: https://github.com/neilotoole/sq/issues/162
[#164]: https://github.com/neilotoole/sq/issues/164
[#173]: https://github.com/neilotoole/sq/issues/173
[#185]: https://github.com/neilotoole/sq/issues/185
[#187]: https://github.com/neilotoole/sq/issues/187
[#189]: https://github.com/neilotoole/sq/issues/189
[#191]: https://github.com/neilotoole/sq/issues/191
[#192]: https://github.com/neilotoole/sq/issues/192
[#199]: https://github.com/neilotoole/sq/issues/199
[#229]: https://github.com/neilotoole/sq/issues/229
[#244]: https://github.com/neilotoole/sq/issues/244
[#252]: https://github.com/neilotoole/sq/issues/252
[#254]: https://github.com/neilotoole/sq/issues/254
[#256]: https://github.com/neilotoole/sq/issues/256
[#258]: https://github.com/neilotoole/sq/issues/258
[#261]: https://github.com/neilotoole/sq/issues/261
[#263]: https://github.com/neilotoole/sq/issues/263
[#270]: https://github.com/neilotoole/sq/issues/270
[#277]: https://github.com/neilotoole/sq/issues/277
[#279]: https://github.com/neilotoole/sq/issues/279
[#307]: https://github.com/neilotoole/sq/issues/307
[#308]: https://github.com/neilotoole/sq/pull/308
[#335]: https://github.com/neilotoole/sq/issues/335
[#338]: https://github.com/neilotoole/sq/issues/338
[#340]: https://github.com/neilotoole/sq/pull/340
[#353]: https://github.com/neilotoole/sq/issues/353
[#415]: https://github.com/neilotoole/sq/issues/415
[#437]: https://github.com/neilotoole/sq/issues/437
[#445]: https://github.com/neilotoole/sq/issues/445
[#446]: https://github.com/neilotoole/sq/issues/446
[#484]: https://github.com/neilotoole/sq/issues/484
[#498]: https://github.com/neilotoole/sq/issues/498
[#469]: https://github.com/neilotoole/sq/issues/469
[#470]: https://github.com/neilotoole/sq/issues/470
[#471]: https://github.com/neilotoole/sq/issues/471
[#499]: https://github.com/neilotoole/sq/issues/499
[#501]: https://github.com/neilotoole/sq/pull/501
[#502]: https://github.com/neilotoole/sq/pull/502
[#503]: https://github.com/neilotoole/sq/pull/503
[#504]: https://github.com/neilotoole/sq/issues/504
[#506]: https://github.com/neilotoole/sq/issues/506
[#520]: https://github.com/neilotoole/sq/issues/520
[#531]: https://github.com/neilotoole/sq/issues/531
[#532]: https://github.com/neilotoole/sq/issues/532
[#542]: https://github.com/neilotoole/sq/issues/542
[#527]: https://github.com/neilotoole/sq/issues/527
[#546]: https://github.com/neilotoole/sq/pull/546
[#552]: https://github.com/neilotoole/sq/pull/552
[#555]: https://github.com/neilotoole/sq/issues/555
[#556]: https://github.com/neilotoole/sq/pull/556
[#557]: https://github.com/neilotoole/sq/pull/557
[#558]: https://github.com/neilotoole/sq/pull/558
[#559]: https://github.com/neilotoole/sq/pull/559
[#560]: https://github.com/neilotoole/sq/pull/560
[#561]: https://github.com/neilotoole/sq/pull/561
[#562]: https://github.com/neilotoole/sq/pull/562
[#569]: https://github.com/neilotoole/sq/pull/569
[#570]: https://github.com/neilotoole/sq/pull/570
[#571]: https://github.com/neilotoole/sq/pull/571
[#572]: https://github.com/neilotoole/sq/pull/572
[#594]: https://github.com/neilotoole/sq/issues/594
[#601]: https://github.com/neilotoole/sq/issues/601
[#602]: https://github.com/neilotoole/sq/pull/602
[#610]: https://github.com/neilotoole/sq/issues/610
[#612]: https://github.com/neilotoole/sq/issues/612
[#613]: https://github.com/neilotoole/sq/issues/613
[#615]: https://github.com/neilotoole/sq/issues/615
[#616]: https://github.com/neilotoole/sq/issues/616
[#617]: https://github.com/neilotoole/sq/issues/617
[#618]: https://github.com/neilotoole/sq/issues/618
[#628]: https://github.com/neilotoole/sq/issues/628
[#629]: https://github.com/neilotoole/sq/issues/629
[#630]: https://github.com/neilotoole/sq/issues/630
[#633]: https://github.com/neilotoole/sq/issues/633
[#637]: https://github.com/neilotoole/sq/pull/637
[#640]: https://github.com/neilotoole/sq/issues/640
[#646]: https://github.com/neilotoole/sq/issues/646
[#648]: https://github.com/neilotoole/sq/pull/648
[#652]: https://github.com/neilotoole/sq/issues/652
[#658]: https://github.com/neilotoole/sq/pull/658
[#441]: https://github.com/neilotoole/sq/issues/441
[#444]: https://github.com/neilotoole/sq/issues/444
[#660]: https://github.com/neilotoole/sq/issues/660
[#692]: https://github.com/neilotoole/sq/issues/692
[#699]: https://github.com/neilotoole/sq/issues/699
[#716]: https://github.com/neilotoole/sq/issues/716
[#717]: https://github.com/neilotoole/sq/issues/717
[#714]: https://github.com/neilotoole/sq/issues/714
[#720]: https://github.com/neilotoole/sq/issues/720
[#728]: https://github.com/neilotoole/sq/issues/728
[#729]: https://github.com/neilotoole/sq/issues/729
[#741]: https://github.com/neilotoole/sq/issues/741
[#743]: https://github.com/neilotoole/sq/issues/743
[#750]: https://github.com/neilotoole/sq/issues/750
[#752]: https://github.com/neilotoole/sq/issues/752
[#757]: https://github.com/neilotoole/sq/issues/757
[#758]: https://github.com/neilotoole/sq/issues/758
[#759]: https://github.com/neilotoole/sq/issues/759
[#782]: https://github.com/neilotoole/sq/issues/782
[#783]: https://github.com/neilotoole/sq/issues/783
[#821]: https://github.com/neilotoole/sq/issues/821
[#834]: https://github.com/neilotoole/sq/issues/834
[#839]: https://github.com/neilotoole/sq/issues/839
[#844]: https://github.com/neilotoole/sq/issues/844
[#846]: https://github.com/neilotoole/sq/issues/846
[#851]: https://github.com/neilotoole/sq/issues/851
[#853]: https://github.com/neilotoole/sq/issues/853
[#859]: https://github.com/neilotoole/sq/issues/859
[#863]: https://github.com/neilotoole/sq/pull/863
[#865]: https://github.com/neilotoole/sq/pull/865
[#866]: https://github.com/neilotoole/sq/issues/866
[#868]: https://github.com/neilotoole/sq/issues/868
[#900]: https://github.com/neilotoole/sq/pull/900
[#902]: https://github.com/neilotoole/sq/pull/902
[#911]: https://github.com/neilotoole/sq/pull/911
[#915]: https://github.com/neilotoole/sq/pull/915
[#916]: https://github.com/neilotoole/sq/pull/916
[#918]: https://github.com/neilotoole/sq/pull/918
[#919]: https://github.com/neilotoole/sq/pull/919
[#920]: https://github.com/neilotoole/sq/pull/920
[#923]: https://github.com/neilotoole/sq/pull/923
[#926]: https://github.com/neilotoole/sq/pull/926
[#968]: https://github.com/neilotoole/sq/issues/968
[#975]: https://github.com/neilotoole/sq/issues/975
[#976]: https://github.com/neilotoole/sq/pull/976
[#986]: https://github.com/neilotoole/sq/issues/986
[#994]: https://github.com/neilotoole/sq/pull/994
[#1007]: https://github.com/neilotoole/sq/issues/1007
[#1017]: https://github.com/neilotoole/sq/issues/1017
[#1136]: https://github.com/neilotoole/sq/issues/1136
[#1151]: https://github.com/neilotoole/sq/issues/1151
[#1165]: https://github.com/neilotoole/sq/issues/1165
[#1209]: https://github.com/neilotoole/sq/issues/1209
[#1225]: https://github.com/neilotoole/sq/issues/1225
[#1220]: https://github.com/neilotoole/sq/issues/1220
[#1235]: https://github.com/neilotoole/sq/pull/1235
[#1285]: https://github.com/neilotoole/sq/issues/1285
[#1286]: https://github.com/neilotoole/sq/issues/1286
[#1287]: https://github.com/neilotoole/sq/issues/1287
[#1369]: https://github.com/neilotoole/sq/issues/1369
[#1300]: https://github.com/neilotoole/sq/issues/1300
[#1311]: https://github.com/neilotoole/sq/issues/1311
[#1375]: https://github.com/neilotoole/sq/pull/1375
[#1386]: https://github.com/neilotoole/sq/issues/1386
[#1409]: https://github.com/neilotoole/sq/pull/1409
[#1392]: https://github.com/neilotoole/sq/pull/1392
[#1414]: https://github.com/neilotoole/sq/issues/1414
[#1416]: https://github.com/neilotoole/sq/pull/1416
[#1420]: https://github.com/neilotoole/sq/issues/1420
[#1421]: https://github.com/neilotoole/sq/pull/1421
[#1422]: https://github.com/neilotoole/sq/issues/1422
[#1423]: https://github.com/neilotoole/sq/issues/1423
[#1428]: https://github.com/neilotoole/sq/pull/1428
[#1434]: https://github.com/neilotoole/sq/pull/1434
[#1435]: https://github.com/neilotoole/sq/issues/1435
[homebrew-core-formula]: https://raw.githubusercontent.com/Homebrew/homebrew-core/HEAD/Formula/s/sq.rb
[legacy-tap-formula]: https://raw.githubusercontent.com/neilotoole/homebrew-sq/master/sq.rb
[v0.15.2]: https://github.com/neilotoole/sq/releases/tag/v0.15.2
[v0.15.3]: https://github.com/neilotoole/sq/compare/v0.15.2...v0.15.3
[v0.15.4]: https://github.com/neilotoole/sq/compare/v0.15.3...v0.15.4
[v0.15.11]: https://github.com/neilotoole/sq/compare/v0.15.4...v0.15.11
[v0.16.0]: https://github.com/neilotoole/sq/compare/v0.15.11...v0.16.0
[v0.16.1]: https://github.com/neilotoole/sq/compare/v0.16.0...v0.16.1
[v0.17.0]: https://github.com/neilotoole/sq/compare/v0.16.1...v0.17.0
[v0.18.0]: https://github.com/neilotoole/sq/compare/v0.17.0...v0.18.0
[v0.18.2]: https://github.com/neilotoole/sq/compare/v0.18.0...v0.18.2
[v0.19.0]: https://github.com/neilotoole/sq/compare/v0.18.2...v0.19.0
[v0.20.0]: https://github.com/neilotoole/sq/compare/v0.19.0...v0.20.0
[v0.21.3]: https://github.com/neilotoole/sq/compare/v0.20.0...v0.21.3
[v0.23.0]: https://github.com/neilotoole/sq/compare/v0.21.3...v0.23.0
[v0.24.0]: https://github.com/neilotoole/sq/compare/v0.23.0...v0.24.0
[v0.24.1]: https://github.com/neilotoole/sq/compare/v0.24.0...v0.24.1
[v0.24.2]: https://github.com/neilotoole/sq/compare/v0.24.1...v0.24.2
[v0.24.3]: https://github.com/neilotoole/sq/compare/v0.24.2...v0.24.3
[v0.24.4]: https://github.com/neilotoole/sq/compare/v0.24.3...v0.24.4
[v0.25.0]: https://github.com/neilotoole/sq/compare/v0.24.4...v0.25.0
[v0.25.1]: https://github.com/neilotoole/sq/compare/v0.25.0...v0.25.1
[v0.26.0]: https://github.com/neilotoole/sq/compare/v0.25.1...v0.26.0
[v0.27.0]: https://github.com/neilotoole/sq/compare/v0.26.0...v0.27.0
[v0.28.0]: https://github.com/neilotoole/sq/compare/v0.27.0...v0.28.0
[v0.29.0]: https://github.com/neilotoole/sq/compare/v0.28.0...v0.29.0
[v0.30.0]: https://github.com/neilotoole/sq/compare/v0.29.0...v0.30.0
[v0.31.0]: https://github.com/neilotoole/sq/compare/v0.30.0...v0.31.0
[v0.32.0]: https://github.com/neilotoole/sq/compare/v0.31.0...v0.32.0
[v0.33.0]: https://github.com/neilotoole/sq/compare/v0.32.0...v0.33.0
[v0.34.0]: https://github.com/neilotoole/sq/compare/v0.33.0...v0.34.0
[v0.34.1]: https://github.com/neilotoole/sq/compare/v0.34.0...v0.34.1
[v0.34.2]: https://github.com/neilotoole/sq/compare/v0.34.1...v0.34.2
[v0.35.0]: https://github.com/neilotoole/sq/compare/v0.34.2...v0.35.0
[v0.36.0]: https://github.com/neilotoole/sq/compare/v0.35.0...v0.36.0
[v0.36.1]: https://github.com/neilotoole/sq/compare/v0.36.0...v0.36.1
[v0.36.2]: https://github.com/neilotoole/sq/compare/v0.36.1...v0.36.2
[v0.37.0]: https://github.com/neilotoole/sq/compare/v0.36.2...v0.37.0
[v0.37.1]: https://github.com/neilotoole/sq/compare/v0.37.0...v0.37.1
[v0.38.0]: https://github.com/neilotoole/sq/compare/v0.37.1...v0.38.0
[v0.38.1]: https://github.com/neilotoole/sq/compare/v0.38.0...v0.38.1
[v0.39.0]: https://github.com/neilotoole/sq/compare/v0.38.1...v0.39.0
[v0.39.1]: https://github.com/neilotoole/sq/compare/v0.39.0...v0.39.1
[v0.40.0]: https://github.com/neilotoole/sq/compare/v0.39.1...v0.40.0
[v0.41.0]: https://github.com/neilotoole/sq/compare/v0.40.0...v0.41.0
[v0.41.1]: https://github.com/neilotoole/sq/compare/v0.41.0...v0.41.1
[v0.42.0]: https://github.com/neilotoole/sq/compare/v0.41.1...v0.42.0
[v0.42.1]: https://github.com/neilotoole/sq/compare/v0.42.0...v0.42.1
[v0.43.0]: https://github.com/neilotoole/sq/compare/v0.42.1...v0.43.0
[v0.43.1]: https://github.com/neilotoole/sq/compare/v0.43.0...v0.43.1
[v0.44.0]: https://github.com/neilotoole/sq/compare/v0.43.1...v0.44.0
[v0.45.0]: https://github.com/neilotoole/sq/compare/v0.44.0...v0.45.0
[v0.46.0]: https://github.com/neilotoole/sq/compare/v0.45.0...v0.46.0
[v0.46.1]: https://github.com/neilotoole/sq/compare/v0.46.0...v0.46.1
[v0.47.0]: https://github.com/neilotoole/sq/compare/v0.46.1...v0.47.0
[v0.47.1]: https://github.com/neilotoole/sq/compare/v0.47.0...v0.47.1
[v0.47.2]: https://github.com/neilotoole/sq/compare/v0.47.1...v0.47.2
[v0.47.3]: https://github.com/neilotoole/sq/compare/v0.47.2...v0.47.3
[v0.47.4]: https://github.com/neilotoole/sq/compare/v0.47.3...v0.47.4
[v0.48.1]: https://github.com/neilotoole/sq/compare/v0.47.4...v0.48.1
[v0.48.3]: https://github.com/neilotoole/sq/compare/v0.48.1...v0.48.3
[v0.48.4]: https://github.com/neilotoole/sq/compare/v0.48.3...v0.48.4
[v0.48.5]: https://github.com/neilotoole/sq/compare/v0.48.4...v0.48.5
[v0.48.10]: https://github.com/neilotoole/sq/compare/v0.48.5...v0.48.10
[v0.48.11]: https://github.com/neilotoole/sq/compare/v0.48.10...v0.48.11
[v0.48.12]: https://github.com/neilotoole/sq/compare/v0.48.11...v0.48.12
[v0.49.0]: https://github.com/neilotoole/sq/compare/v0.48.12...v0.49.0
[v0.50.0]: https://github.com/neilotoole/sq/compare/v0.49.0...v0.50.0
[v0.50.2]: https://github.com/neilotoole/sq/compare/v0.50.0...v0.50.2
[v0.51.0]: https://github.com/neilotoole/sq/compare/v0.50.2...v0.51.0
[v0.52.0]: https://github.com/neilotoole/sq/compare/v0.51.0...v0.52.0
[v0.53.0]: https://github.com/neilotoole/sq/compare/v0.52.0...v0.53.0
[v0.54.0]: https://github.com/neilotoole/sq/compare/v0.53.0...v0.54.0
[v0.54.1]: https://github.com/neilotoole/sq/compare/v0.54.0...v0.54.1
[v0.55.0]: https://github.com/neilotoole/sq/compare/v0.54.1...v0.55.0
[v0.56.0]: https://github.com/neilotoole/sq/compare/v0.55.0...v0.56.0
