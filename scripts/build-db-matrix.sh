#!/usr/bin/env bash
# Build a GitHub Actions matrix-include array from a selection.
#
# Usage: build-db-matrix.sh <selection-json>
#   selection-json: {"postgres":["12","latest"],"mysql":["bookends"],"*":["oldest"]}
# Emits a JSON array of {engine,tag,image,port,container_port,container_env,env}
# on stdout.
# port is the host port the DSN uses; container_port is the port the image
# listens on, which defaults to port. They differ for an engine that shares an
# image's default port with another engine, such as mariadb (3307 on the host,
# 3306 in the container), so both can run side by side locally. container_env
# holds the envars to start the container with, and defaults to {}. env is the
# name of the envar that the tests read the DSN from.
#
# Selection grammar. Each engine key maps to a list of selectors:
#   <tag>      an explicit numeric tag such as 18, 5.7 or 2019. Passes through
#              even if absent from the engine's tags list, so a new image can
#              be tried before it is added to .github/sakila-db.json.
#   latest     the floating :latest image
#   newest     the first entry in the engine's tags (tags are newest-first)
#   oldest     the last entry in the engine's tags
#   bookends   newest + oldest
#   all        every entry in the engine's tags
# Only latest names the floating image. The others are pinned tags, so a
# scheduled or PR run doesn't change when sakiladb publishes a new release;
# a new release is tested once it's added to sakila-db.json (or dispatched
# by name or as latest).
# Any other word is an error. The engine key "*" expands to every engine in
# sakila-db.json; explicit engine keys alongside "*" append to that engine.
#
# Keywords resolve to tag strings here, and exact-string duplicates are dropped
# (first occurrence wins), which is what makes "bookends" on a single-tag
# engine one leg. Same-image duplicates such as latest and 18 are
# dedup-db-matrix.sh's job.
#
# The `image` field is the fully-qualified pull ref, built once here so both the
# test job's docker pull and dedup-db-matrix.sh consume the same string;
# the registry is defined in exactly one place. Registry defaults to GHCR
# (ghcr.io/sakiladb), which isn't subject to Docker Hub's anonymous pull rate
# limits; override with SAKILADB_REGISTRY. SAKILADB_CONFIG overrides the path
# to sakila-db.json (the hermetic test uses it to feed synthetic manifests).
#
# Note: the DSN is deliberately NOT included. It contains credentials that
# GitHub masks as a secret, and a job output containing a masked value is
# dropped (not passed to downstream jobs), which would silently empty the
# matrix. The test job looks up the DSN from .github/sakila-db.json at runtime.
set -euo pipefail

selection="${1:?usage: build-db-matrix.sh <selection-json>}"
config="${SAKILADB_CONFIG:-$(cd "$(dirname "$0")/.." && pwd)/.github/sakila-db.json}"
registry="${SAKILADB_REGISTRY:-ghcr.io/sakiladb}"
registry="${registry%/}" # tolerate a trailing slash in the override

jq -cn \
  --argjson sel "$selection" \
  --slurpfile cfg "$config" \
  --arg registry "$registry" '
  ($cfg[0]) as $c
  # Expand "*" to every engine, then append explicit engine entries, so that
  # {"*":["latest"],"postgres":["9"]} yields postgres: ["latest","9"].
  | ( (if ($sel | has("*")) then [ $c | keys[] | {key: ., value: $sel["*"]} ] else [] end)
      + [ $sel | to_entries[] | select(.key != "*") ] )
  | group_by(.key)
  | map({key: .[0].key, value: (map(.value) | add)})
  | [ .[]
      | .key as $engine
      | ($c[$engine] // error("unknown engine: \($engine)")) as $e
      | [ .value[]
          | if . == "latest" then "latest"
            elif . == "newest" then ($e.tags[0] // error("engine \($engine) has no tags; newest needs one"))
            elif . == "oldest" then ($e.tags[-1] // error("engine \($engine) has no tags; oldest needs one"))
            elif . == "bookends" then (($e.tags[0], $e.tags[-1]) // error("engine \($engine) has no tags; bookends needs one"))
            elif . == "all" then (if ($e.tags | length) == 0 then error("engine \($engine) has no tags; all needs one") else $e.tags[] end)
            elif test("^[0-9]+(\\.[0-9]+)*$") then .
            else error("unknown selector \"\(.)\" for engine \($engine)")
            end ]
      # Drop exact-string duplicates; first occurrence wins.
      | reduce .[] as $t ([]; if any(.[]; . == $t) then . else . + [$t] end)
      | .[]
      | {
          engine: $engine,
          tag:    .,
          image:  "\($registry)/\($engine):\(.)",
          port:   $e.port,
          container_port: ($e.container_port // $e.port),
          container_env: ($e.container_env // {}),
          env:    $e.env
        } ]
'
