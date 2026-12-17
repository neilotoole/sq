# ClickHouse and MariaDB Connector/C

The ClickHouse client in the full `sq` image statically links MariaDB Connector/C.
MariaDB Connector/C is licensed under the GNU Lesser General Public License.
See `/usr/share/licenses/clickhouse/MariaDB-COPYING.LIB` in the image or the
[upstream license](https://github.com/ClickHouse/mariadb-connector-c/blob/b3c09ab333c2ef9277291e721871a2bafca6e8bf/COPYING.LIB).

The corresponding source and build instructions for the amd64 and arm64 binaries
are published alongside each full image. For example, for image tag `v0.57.0-full`,
download the companion artifact from the same registry as the image:

```shell
regctl artifact get ghcr.io/neilotoole/sq:v0.57.0-full-source > clickhouse-source.tar.gz
# Or use docker.io/neilotoole/sq:v0.57.0-full-source
```

The archive includes ClickHouse, its pinned submodules including ClickHouse's
patched MariaDB Connector/C, and the instructions for building with a modified
connector. You may modify the linked work for your own use and reverse engineer
it to debug those modifications under the terms of LGPL 2.1 section 6.
