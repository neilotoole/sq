FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS base

# Set by buildx for the target platform and architecture.
ARG TARGETPLATFORM
ARG TARGETARCH

LABEL org.opencontainers.image.source='https://github.com/neilotoole/sq'
LABEL org.opencontainers.image.description='sq data wrangler, on Alpine Linux'
LABEL org.opencontainers.image.licenses='MIT'

WORKDIR /root

RUN apk add --no-cache curl gnupg wget bash bash-completion zsh \
    tzdata git jq coreutils utmps nano sqlite

RUN --mount=type=bind,source=packages/docker,target=/tmp/docker-packaging \
    sh /tmp/docker-packaging/alpine-yq-install.sh "$TARGETARCH"

# GoReleaser puts the exact release binary in the per-platform build context.
# Set its permissions in the COPY layer so the binary occupies one layer.
COPY --chmod=0755 $TARGETPLATFORM/sq /usr/local/bin/sq
# Tells sq that it is running in this image, and which variant: see
# cli/versioncheck/channel.go.
RUN echo slim > /etc/sq-image
RUN mkdir -p /etc/bash_completion.d/ \
    && sq completion bash > /etc/bash_completion.d/sq \
    && echo "source /etc/bash/bash_completion.sh" >> /etc/bash/bashrc

RUN --mount=type=bind,source=packages/docker,target=/tmp/docker-packaging \
    sh /tmp/docker-packaging/configure-oh-my-zsh.sh

COPY --chmod=0755 packages/docker/entrypoint.sh /entrypoint.sh
ENTRYPOINT ["/entrypoint.sh"]

FROM base AS full

RUN echo full > /etc/sq-image

# mysql-client uses MariaDB's auth plugins, including caching_sha2_password.
# The standalone DuckDB CLI needs libstdc++.
RUN apk add --no-cache vim postgresql-client mysql-client mariadb-connector-c libstdc++
RUN --mount=type=bind,source=packages/docker,target=/tmp/docker-packaging \
    bash /tmp/docker-packaging/alpine-mssql-tools-install.sh
ENV PATH=$PATH:/opt/mssql-tools18/bin

RUN --mount=type=bind,source=packages/docker,target=/tmp/docker-packaging \
    sh /tmp/docker-packaging/alpine-cli-tools-install.sh "$TARGETARCH"

# Compare the two actual DuckDB binaries before publishing a full image.
RUN --network=none --mount=type=bind,source=packages/docker/check-duckdb.sh,target=/tmp/check-duckdb.sh \
    sh /tmp/check-duckdb.sh

FROM base AS slim
