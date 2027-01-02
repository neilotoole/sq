# A local stand-in for our apt repo (pkg.sq.io/apt), for
# scripts/test-install-sh.sh. See repo.py.
FROM debian:stable-slim
RUN apt-get update \
  && apt-get install -y --no-install-recommends gnupg openssl python3 python3-yaml \
  && rm -rf /var/lib/apt/lists/*
