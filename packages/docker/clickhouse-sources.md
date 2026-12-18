# ClickHouse third-party licenses and source

The ClickHouse binary in the full `sq` image statically links these libraries
under the GNU Lesser General Public License:

| Library             | License file under `/usr/share/licenses/clickhouse/` |
| ------------------- | ---------------------------------------------------- |
| GNU SASL            | `libgsasl/LICENSE`                                   |
| LemmaGen            | `lemmagen-c/LICENSE`                                 |
| libssh              | `libssh/COPYING`                                     |
| MariaDB Connector/C | `mariadb-connector-c/COPYING.LIB`                    |

The corresponding source and build instructions for the amd64 and arm64 binaries
are published alongside each full image. For example, for image tag `v0.57.0-full`,
download the companion artifact from the same registry as the image:

```shell
regctl artifact get ghcr.io/neilotoole/sq:v0.57.0-full-source > clickhouse-source.tar.gz
# Or use docker.io/neilotoole/sq:v0.57.0-full-source
```

The archive includes ClickHouse, its pinned submodules, the library license
texts, and instructions for rebuilding with modified libraries. You may modify
the linked work for your own use and reverse engineer it to debug those
modifications under the terms of LGPL 2.1 section 6.
