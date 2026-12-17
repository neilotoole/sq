# `sq` Docker image

The `sq` Docker image is based on Alpine Linux.

The image is published to both
[GitHub Container Registry](https://github.com/neilotoole/sq/pkgs/container/sq)
(`ghcr.io/neilotoole/sq`) and [Docker Hub](https://hub.docker.com/r/neilotoole/sq)
(`neilotoole/sq`). The two are the same multi-arch image (amd64 and arm64),
cosign-signed, carrying SLSA build provenance and an SPDX SBOM.

## Included tools

| Purpose          | Tools                                                                                                                    |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------ |
| Data wrangling   | `sq`, `jq`, Mike Farah's `yq`                                                                                            |
| Database clients | `sqlite3`, `psql`, MySQL/MariaDB client, SQL Server tools (`sqlcmd`, `bcp`), `duckdb`, `clickhouse-client`, `databricks` |
| File transfers   | `curl`, `wget`                                                                                                           |
| Shells           | Bash and Zsh with Oh My Zsh                                                                                              |
| Editors          | Vim, Nano                                                                                                                |
| Utilities        | Git, GnuPG, GNU coreutils                                                                                                |

Both Bash and Zsh have tab completion for `sq`.

## Usage

### Docker

```shell
# Shell into a one-time container.
$ docker run -it ghcr.io/neilotoole/sq zsh

# Start container named "sq-shell" detached (in the background).
$ docker run -d --name sq-shell ghcr.io/neilotoole/sq
# Shell into that container.
$ docker exec -it sq-shell zsh
```

### Kubernetes

```shell
# Start pod named "sq-shell".
$ kubectl run sq-shell --image ghcr.io/neilotoole/sq
# Shell into the pod.
$ kubectl exec -it sq-shell -- zsh
```

### Filter YAML with `yq`

From a shell in the image, list the table names in a registered source such
as `@sakila`.

```shell
sq inspect --yaml @sakila | yq '.tables[].name'
```

### Query files with `duckdb`

The image includes the [DuckDB CLI for Alpine](https://duckdb.org/docs/stable/dev/building/linux)
on amd64 and arm64. From a shell in the image, open a database or query a Parquet file.

```shell
duckdb -readonly data.duckdb
duckdb -c "SELECT * FROM 'data.parquet' LIMIT 5"
```

### Query ClickHouse

Use `clickhouse client` or `clickhouse-client` to run native queries. For a
TLS-enabled connection, use your server hostname and username. The client
prompts for a password with `--password`.

```shell
clickhouse client --host clickhouse.example.com --secure --port 9440 \
  --user myuser --password --query 'SELECT version()'
```

The bundled amd64 client requires x86-64-v3, including AVX2. The bundled arm64
client needs a newer CPU than ARMv8.0 cores such as the Cortex-A72 in a Raspberry
Pi 4. On older hosts or VMs without the required CPU features, use a compatible
ClickHouse client build or query ClickHouse through `sq`.

### List Databricks SQL warehouses

Configure credentials for your workspace before running warehouse commands.
[Databricks CLI authentication](https://docs.databricks.com/aws/en/dev-tools/cli/authentication)

```shell
databricks warehouses list
```

The image includes the Databricks CLI license at `/usr/share/licenses/databricks-cli/LICENSE`.
The license covers use with Databricks services and sets terms for redistribution.
[Databricks CLI license](https://github.com/databricks/cli/blob/v1.31.0/LICENSE)

Third-party notices for Databricks and DuckDB are included under
`/usr/share/licenses/databricks-cli/` and `/usr/share/licenses/duckdb/`.
The `yq` notices are under `/usr/share/licenses/yq-go/`.
