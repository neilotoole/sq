FROM alpine:3.25

# Set by buildx for the target platform and architecture.
ARG TARGETPLATFORM
ARG TARGETARCH

LABEL org.opencontainers.image.source='https://github.com/neilotoole/sq'
LABEL org.opencontainers.image.description='sq data wrangler, on Alpine Linux'
LABEL org.opencontainers.image.licenses=MIT

WORKDIR /root

# mysql-client is MariaDB's client. mariadb-connector-c provides its auth
# plugins, including caching_sha2_password, the default on MySQL 8.0 and later.
# DuckDB's musl CLI links libstdc++.
RUN apk add --update --no-cache curl gnupg wget bash bash-completion zsh \
    tzdata git jq yq-go coreutils utmps vim nano libstdc++ \
    sqlite postgresql-client mysql-client mariadb-connector-c

# Alpine's yq-go package omits the upstream license.
COPY packages/docker/licenses/yq-go.txt /usr/share/licenses/yq-go/LICENSE

RUN --mount=type=bind,source=packages/docker,target=/tmp/docker-packaging \
    sh /tmp/docker-packaging/alpine-cli-tools-install.sh "$TARGETARCH"

# This Dockerfile is built by GoReleaser (see .goreleaser-docker.yml). GoReleaser
# assembles a build context containing the freshly-built sq binary for each
# platform at <os>/<arch>/sq (for example linux/arm64/sq), plus the helper
# scripts below (declared as `extra_files`, which preserve their repo-relative
# path). Building from the just-built binary means the image always matches this
# exact release; there's no fetch of the "latest" GitHub release at build time.

# Microsoft SQL Server Tools are slightly trickier to install.
COPY packages/docker/alpine-mssql-tools-install.sh ./alpine-mssql-tools-install.sh
RUN chmod +x ./alpine-mssql-tools-install.sh
RUN ./alpine-mssql-tools-install.sh
ENV PATH=$PATH:/opt/mssql-tools18/bin

# Install sq from the per-platform binary GoReleaser placed in the build context.
# `sq completion bash` doubles as a liveness check that the copied binary runs.
# We deliberately avoid `sq version` here: it makes a best-effort (non-fatal)
# network call to check for updates, which would reintroduce a build-time
# network dependency, the very thing this approach removes.
COPY $TARGETPLATFORM/sq /usr/local/bin/sq
RUN chmod +x /usr/local/bin/sq \
    && mkdir -p /etc/bash_completion.d/ \
    && sq completion bash > /etc/bash_completion.d/sq \
    && echo "source /etc/bash/bash_completion.sh" >> /etc/bash/bashrc

# Reject an engine/CLI version mismatch before either platform image is published.
RUN --network=none --mount=type=bind,source=packages/docker/check-duckdb.sh,target=/tmp/check-duckdb.sh \
    sh /tmp/check-duckdb.sh

# Configure zsh.
COPY packages/docker/sq.zsh-theme ./sq.zsh-theme
COPY packages/docker/configure-oh-my-zsh.sh ./configure-oh-my-zsh.sh
RUN chmod +x ./configure-oh-my-zsh.sh
RUN ./configure-oh-my-zsh.sh

# Clean up.
RUN rm ./alpine-mssql-tools-install.sh ./configure-oh-my-zsh.sh

COPY packages/docker/entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
ENTRYPOINT ["/entrypoint.sh"]
