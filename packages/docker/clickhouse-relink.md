# Rebuild ClickHouse with modified LGPL libraries

`ClickHouse/` contains the source from the pinned release and the complete checked-out
submodule tree. See `revisions.txt` for the exact commits. The LGPL libraries and their
license files are under `ClickHouse/contrib/`.

| Library             | Submodule              | License file  |
| ------------------- | ---------------------- | ------------- |
| GNU SASL            | `libgsasl/`            | `LICENSE`     |
| LemmaGen            | `lemmagen-c/`          | `LICENSE`     |
| libssh              | `libssh/`              | `COPYING`     |
| MariaDB Connector/C | `mariadb-connector-c/` | `COPYING.LIB` |

1. Edit or replace the library source in its submodule directory. The corresponding
   directory with the `-cmake` suffix contains the ClickHouse build integration.
2. On a Linux build host, install Clang/LLVM 23 with lld, CMake, Ninja, Python 3, Perl,
   GNU grep and findutils, NASM, Yasm, and the usual C/C++ build tools. Install the
   Rust nightly and musl targets required by this source tree:

   ```shell
   rustup toolchain install nightly-2026-11-02 --component rust-src \
     --target x86_64-unknown-linux-musl --target aarch64-unknown-linux-musl
   ```

   The upstream tool and library setup is in
   `ClickHouse/ci/docker/fasttest/Dockerfile` and
   `ClickHouse/ci/docker/binary-builder/Dockerfile`. Use the matching target architecture
   and enough disk space and memory for a ClickHouse release build. The upstream
   architecture-specific release flags are in `ClickHouse/ci/jobs/build_clickhouse.py`.
3. From this archive's root, run `bash build-clickhouse-from-source.sh amd64` or
   `bash build-clickhouse-from-source.sh arm64`. This builds the program from source with
   your modified libraries. It passes the archive's source path to the license generator so
   it can run without Git metadata. It omits the upstream optimization profiles and debug packaging.
   The script checks that MySQL, HDFS, and NLP support are enabled in the result.
4. Use the resulting `build-x86_64/programs/clickhouse` or
   `build-aarch64/programs/clickhouse` as `/usr/local/bin/clickhouse` in a derived image.
   The client command is a symlink to that binary.
