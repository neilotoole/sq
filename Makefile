# Makefile for sq: a local developer convenience entry point.
#
# CI mostly does not use this Makefile: the GitHub workflows under
# .github/workflows/ invoke go / bun / goreleaser directly. CI uses the
# ShellCheck targets below, and devcontainer.yml runs make gen, make lint and
# make test-short inside the dev container. This file is primarily maintained
# for macOS, but should work on Linux.
#
# Self-documenting: every target carries a "## help text" comment, and
# `make help` (the default target) prints them. When adding a target, append
# "## <one-line description>" to its rule so it shows up in the help listing.

# Print help instead of running a heavy pipeline when invoked with no target.
.DEFAULT_GOAL := help

# ---- Build metadata (stamped into the binary via -ldflags) ----------------

PKG             := github.com/neilotoole/sq
VERSION_PKG     := $(PKG)/cli/buildinfo
# buildinfo panics at startup on a version that isn't valid semver, so only a
# release tag (v0.56.0, or v0.56.0-38-gcb87b2cc past it) is stamped. Every
# tag that isn't exactly vX.Y.Z (v1-backup, v1.2.3.4, v1/backup) is excluded
# before git describe picks the nearest tag, so such a tag can't be stamped or
# hide a release tag behind it. All of refs/tags is listed, since a 'v*'
# pattern doesn't descend into v1/ but describe's --match glob does. The tags
# are listed with plumbing (for-each-ref), not `git tag -l`, whose output user
# config such as column.tag can change. Last, the output must have the exact
# vX.Y.Z[-N-gHASH][-dirty] form: describe prints an annotated tag's own name,
# which can differ from its ref name, and anything else git might print
# shouldn't reach buildinfo either.
#
# A checkout with no release tag in its history (a --no-tags clone, a shallow
# clone that stops before the last release tag, no .git) leaves Version unset,
# and the binary reports buildinfo.DefaultVersion (v0.0.0-dev), as a plain
# `go build` does. See https://github.com/neilotoole/sq/issues/1503.
RELEASE_RE      := v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)
RELEASE_TAG_RE  := ^$(RELEASE_RE)$$
DESCRIBE_RE     := ^$(RELEASE_RE)(-[0-9]+-g[0-9a-f]+)?(-dirty)?$$
BUILD_VERSION   := $(shell git describe --tags --dirty --match 'v[0-9]*' $$(git for-each-ref --format='%(refname:strip=2)' refs/tags 2>/dev/null | grep -Ev '$(RELEASE_TAG_RE)' | sed 's/^/--exclude=/') 2>/dev/null | grep -E '$(DESCRIBE_RE)')
BUILD_COMMIT    := $(shell git rev-parse HEAD 2>/dev/null)
BUILD_TIMESTAMP := $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
LDFLAGS         := -X $(VERSION_PKG).Commit=$(BUILD_COMMIT) -X $(VERSION_PKG).Timestamp=$(BUILD_TIMESTAMP)
ifneq ($(BUILD_VERSION),)
LDFLAGS         += -X $(VERSION_PKG).Version=$(BUILD_VERSION)
endif

# CGO build tags for the SQLite features sq turns on (vtable, FTS5, stat4, math
# functions). JSON and the introspection pragmas are built into SQLite and need
# no tag. Keep this list in sync with BUILD_TAGS in the CI workflows, the SQLite
# build tags in the per-platform GoReleaser configs, and build-tags in
# .golangci.yml. `git grep sqlite_fts5` finds the lists. sqlite_icu is left out
# because it adds a runtime dependency on ICU. See #1518.
export BUILD_TAGS := sqlite_vtable sqlite_stat4 sqlite_fts5 sqlite_math_functions

# On macOS (Xcode 15+), CGO/SQLite pass -lm to the linker more than once, which
# prints a harmless but noisy "ld: warning: ignoring duplicate libraries: '-lm'".
# Suppress it here; no-op on other platforms.
#
# Only the linker in Xcode 15 and later knows the flag: Xcode 14's fails the
# link with "ld: unknown option", which broke the MacPorts port (it builds sq
# via this Makefile) on macOS 12 and 13 (#1500). So add the flag only if a
# trivial link accepts it, using the compiler and linker flags the build will
# use: go's CGO_LDFLAGS (the caller's, or go's default), and a CC given on the
# make command line, which make exports to the recipes but $(shell) doesn't see
# (GNU Make 3.81); otherwise go's own CC. $(shell) doesn't see a CGO_LDFLAGS
# given on the make command line either, so the flag isn't added then.
#
# Pass the flag with -extldflags, which only affects the final link, and not in
# CGO_LDFLAGS. That is part of the build cache key of every cgo package, so
# setting it here made go compile SQLite, and each package that imports it, once
# for make and again for a plain `go build` or `go test`.
#
# GOFLAGS carries it to every go command the recipes run, including those in
# scripts. Append to the caller's GOFLAGS (or the `go env -w` value), unless it
# sets -ldflags, which this would replace. A -ldflags on the command line, as in
# build and install, replaces the one in GOFLAGS, so LDFLAGS needs the flag too.
#
# The probe's shell would expand or act on some characters in CC or
# CGO_LDFLAGS (dollar signs, backslashes, globs, operators) that go passes
# through literally, and then the probe would test a different compiler or
# arguments than the build uses. So if either contains any of them, skip the
# probe and leave the flag out: it only hides a warning.
NO_WARN_DUP_LIBS := -Wl,-no_warn_duplicate_libraries
EXTLDFLAGS_ARG := -extldflags=$(NO_WARN_DUP_LIBS)
NOT_LITERAL_IN_SHELL := $$ ` \ * ? [ ] ~ { } ; & | < > ( ) ! \#
ifeq ($(shell uname -s),Darwin)
ifeq ($(filter command line override,$(origin CGO_LDFLAGS)),)
ifneq ($(filter command line override,$(origin CC)),)
PROBE_CC := $(CC)
else
PROBE_CC := $(shell go env CC)
endif
BASE_CGO_LDFLAGS := $(shell go env CGO_LDFLAGS)
ifeq ($(strip $(foreach c,$(NOT_LITERAL_IN_SHELL),$(findstring $(c),$(PROBE_CC) $(BASE_CGO_LDFLAGS)))),)
ifneq ($(shell tmp=$$(mktemp) && printf 'int main(void){return 0;}\n' | $(PROBE_CC) -x c - $(BASE_CGO_LDFLAGS) $(NO_WARN_DUP_LIBS) -o "$$tmp" 2>/dev/null && echo ok; rm -f "$$tmp"),)
LDFLAGS += $(EXTLDFLAGS_ARG)
BASE_GOFLAGS := $(shell go env GOFLAGS)
ifeq ($(findstring -ldflags,$(BASE_GOFLAGS)),)
export GOFLAGS := $(BASE_GOFLAGS) -ldflags=$(EXTLDFLAGS_ARG)
endif
endif
endif
endif
endif

# ---- Help -----------------------------------------------------------------

.PHONY: help
help: ## Print this help listing (the default target).
	@awk -F':.*## ' '/^[a-zA-Z0-9_-]+:.*## /{printf "  \033[36m%-28s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# ---- Build, test, install -------------------------------------------------

.PHONY: all
all: gen fmt lint test build install ## Run the full local pipeline: gen, fmt, lint, test, build, install.

.PHONY: test
test: ## Run all tests (SQL-driver tests need the sakiladb/* Docker images).
	@go test -tags "$(BUILD_TAGS)" ./...

.PHONY: test-short
test-short: ## Run tests with -short (skips long-running / container-backed tests).
	@# See: https://pkg.go.dev/testing#Short
	@go test -short -tags "$(BUILD_TAGS)" ./...

.PHONY: test-race
test-race: ## Run tests with -short under the race detector (slower; needs cgo).
	@# See: https://go.dev/doc/articles/race_detector
	@# -count=1: a cached pass would skip the run that might race.
	@go test -race -count=1 -short -tags "$(BUILD_TAGS)" ./...

# How long `make fuzz` runs each fuzz target, in `go test -fuzztime` form.
FUZZTIME ?= 1m

.PHONY: fuzz
fuzz: ## Fuzz each libsq fuzz target for FUZZTIME (default 1m), as the weekly CI job does.
	@# See scripts/fuzz.sh and docs/CI.md#fuzzing. A failing input lands in the
	@# package's testdata/fuzz/<FuzzName>/; commit it once the bug is fixed.
	@BUILD_TAGS="$(BUILD_TAGS)" bash scripts/fuzz.sh -t "$(FUZZTIME)"

.PHONY: build
build: ## Build the sq binary for the local platform to dist/sq.
	@# -w leaves out DWARF debug info, which more than halves the link time. Stack
	@# traces don't need it, but debuggers do: see docs/DEVELOPER.md#debugging.
	@# install keeps it, since packagers use that target.
	@mkdir -p dist
	@go build -ldflags "$(LDFLAGS) -w" -tags "$(BUILD_TAGS)" -o dist/sq

.PHONY: install
install: ## Build and install sq into the Go bin dir (GOBIN/GOPATH/bin).
	@go install -ldflags "$(LDFLAGS)" -tags "$(BUILD_TAGS)"

# ---- Dependencies & clone setup -------------------------------------------

.PHONY: deps
deps: ## Install dev dependencies: bun packages (dprint, biome, JSON Schema) + Go modules.
	@# bun provides the formatting/lint tooling used by fmt, lint, and the site.
	@bun install --frozen-lockfile
	@# Pre-fetch Go module deps (including test-only ones); go build/test would
	@# fetch them lazily otherwise. Unlike go mod download, this pulls only
	@# what the build graph needs, not every module in go.sum.
	@go list -deps -test ./... > /dev/null
	@cd tools/jsonschemer && go list -deps -test ./... > /dev/null

.PHONY: init
init: deps ## One-time clone setup: install deps and activate the git hooks.
	@# Point git at the repo's tracked hooks (.githooks) so the pre-commit
	@# formatting check runs. core.hooksPath is per-clone local config (git won't
	@# run cloned hooks until told to), so this is idempotent and run once per
	@# clone. Bypass a hook for a single commit with `git commit --no-verify`.
	@cur=$$(git config --get core.hooksPath 2>/dev/null || true); \
		if [ -n "$$cur" ] && [ "$$cur" != ".githooks" ]; then \
			echo "warning: replacing existing core.hooksPath ($$cur) with .githooks" >&2; \
		fi
	@git config core.hooksPath .githooks
	@echo "Activated git hooks (.githooks). Bypass a hook with 'git commit --no-verify'."

# ---- Code generation, format & lint ---------------------------------------

.PHONY: jsonschemer
jsonschemer: ## Build the schema tool to dist/jsonschemer.
	@mkdir -p dist
	@cd tools/jsonschemer && go build -tags "$(BUILD_TAGS)" -o ../../dist/jsonschemer .

.PHONY: jsonschema jsonschema-check jsonschemer-test jsonschemer-lint
jsonschema: ## Regenerate JSON Schemas and catalog.
	@cd tools/jsonschemer && go run -tags "$(BUILD_TAGS)" . generate

jsonschema-check: ## Check schema freshness without writing.
	@cd tools/jsonschemer && go run -tags "$(BUILD_TAGS)" . check

jsonschemer-test: ## Test the schema tool in its own module.
	@cd tools/jsonschemer && go test -tags "$(BUILD_TAGS)" ./...

jsonschemer-lint: ## Check the schema tool and its module.
	@bash scripts/lint-jsonschemer.sh

.PHONY: jsonschema-lint jsonschema-test
jsonschema-lint: deps ## Lint JSON Schemas with Vacuum and Sourcemeta.
	@bash scripts/lint-jsonschema.sh

jsonschema-test: deps ## Run uncached schema and CLI tests with both validators.
	@cd tools/jsonschemer && SQ_TEST_JSONSCHEMA_FULL=1 go test -tags "$(BUILD_TAGS)" -count=1 ./...
	@go test -count=1 ./internal/fielddoc ./cli/schemagen
	@SQ_TEST_JSONSCHEMA_FULL=1 go test -count=1 -tags "$(BUILD_TAGS)" -run '^TestJSONSchema' ./cli

.PHONY: jsonschema-release jsonschema-release-verify release-verify
jsonschema-release: ## Prepare a candidate with VERSION=vX.Y.Z and optional SUPERSEDE.
	@bash scripts/jsonschema-release.sh "$(VERSION)" "$(SUPERSEDE)"

jsonschema-release-verify: ## Verify a schema release with VERSION=vX.Y.Z.
	@cd tools/jsonschemer && go run -tags "$(BUILD_TAGS)" . release verify "$(VERSION)"

release-verify: ## Verify VERSION=vX.Y.Z before tagging.
	@bash scripts/release-verify.sh "$(VERSION)"

.PHONY: gen
gen: ## Run code generation (go generate + betteralign on generated code).
	@go generate ./...
	@# betteralign re-orders struct fields in generated code for optimal memory
	@# layout. https://github.com/dkorunic/betteralign
	@# It skips generated files unless -generated_files is set. It exits 3 when
	@# it finds misaligned structs, even with -apply, which is the normal result
	@# right after regeneration, so only other exit codes are failures.
	@out=$$(go tool -modfile=tools/betteralign/go.mod betteralign -apply -generated_files ./libsq/ast/internal/slq 2>&1); \
		rc=$$?; \
		if [ $$rc -ne 0 ] && [ $$rc -ne 3 ]; then \
			printf '%s\n' "$$out" >&2; \
			exit $$rc; \
		fi
	@cd tools/jsonschemer && go run -tags "$(BUILD_TAGS)" . generate

.PHONY: fmt
fmt: ## Format the whole repo (Go imports + dprint for everything else).
	@# Normalize Go import grouping (whole module) and aliasing (only changed
	@# files, since -set-alias is expensive over ./...). Pass --all to alias the
	@# whole module. See the script header for the cost breakdown.
	@bash scripts/fmt-go-imports.sh
	@# dprint formats everything else: Go via the gofumpt plugin, plus markdown,
	@# JSON, YAML, TOML, SCSS/CSS, and site JS. See dprint.json.
	@bunx dprint fmt

.PHONY: fmt-check
fmt-check: ## Check dprint formatting repo-wide (read-only; does not modify files).
	@# This is the dprint half of the Format CI job (which also runs biome lint;
	@# use `make lint` for the full set). The .githooks/pre-commit hook runs this
	@# same dprint check, but only on staged files. See dprint.json for plugins.
	@bunx dprint check --list-different

.PHONY: lint
lint: jsonschema-lint lint-shell ## Run linters: golangci-lint, shellcheck, dprint check, biome.
	go tool -modfile=tools/golangci-lint/go.mod golangci-lint version
	@# Validate .golangci.yml against the schema, as golangci-lint-action does in
	@# CI. `run` accepts some values that `config verify` rejects.
	go tool -modfile=tools/golangci-lint/go.mod golangci-lint config verify
	go tool -modfile=tools/golangci-lint/go.mod golangci-lint run --output.tab.path stdout
	@# CI always runs these. Here, skip them unless something they read has changed.
	@bash scripts/run-script-tests.sh --if-changed "$(SCRIPT_TEST_INPUTS)" $(SCRIPT_TESTS)
	@bash scripts/check-duckdb-pin.sh
	@# Repo-wide formatting gate (markdown, JSON, YAML, TOML, SCSS, Go, JS).
	@bunx dprint check
	@# Static analysis for site JS (replaces eslint).
	@bunx biome lint

# Hermetic tests for the shell scripts (no network; they stub docker, regctl, gh
# and so on), and the paths that they and the scripts read.
SCRIPT_TESTS := \
	scripts/build-db-matrix_test.sh \
	scripts/dedup-db-matrix_test.sh \
	scripts/release-notes_test.sh \
	scripts/release-checks_test.sh \
	scripts/docker-publish_test.sh \
	scripts/publish-clickhouse-source_test.sh \
	scripts/docker-sbom_test.sh \
	scripts/repology-check_test.sh \
	scripts/cpe-check_test.sh \
	scripts/assert-go-test-leaves_test.sh \
	scripts/go-test-shard_test.sh \
	scripts/run-script-tests_test.sh
SCRIPT_TEST_INPUTS := scripts .github packages/docker Makefile

.PHONY: lint-script-tests
lint-script-tests: ## Run all the shell script tests, changed or not.
	@bash scripts/run-script-tests.sh $(SCRIPT_TESTS)

.PHONY: lint-shell
lint-shell: lint-shell-site ## Check shell scripts with the pinned ShellCheck release.
	@.devcontainer/shellcheck.sh \
		.devcontainer/shellcheck.sh \
		.githooks/pre-commit \
		cli/complete_bash.sh \
		drivers/sqlite3/sqlparser/generate.sh \
		grammar/generate.sh \
		install.sh \
		packages/docker/alpine-cli-tools-install.sh \
		packages/docker/alpine-yq-install.sh \
		packages/docker/build-clickhouse-from-source.sh \
		packages/docker/check-duckdb.sh \
		packages/docker/configure-oh-my-zsh.sh \
		sakila-start-local.sh \
		sakila-stop-local.sh \
		scripts/assert-go-test-leaves.sh \
		scripts/assert-go-test-leaves_test.sh \
		scripts/build-db-matrix.sh \
		scripts/build-db-matrix_test.sh \
		scripts/check-darwin-minos.sh \
		scripts/check-darwin-signature.sh \
		scripts/check-duckdb-pin.sh \
		scripts/check-pkg-repos.sh \
		scripts/check-release-tag.sh \
		scripts/compat/build-bundle.sh \
		scripts/compat/features.sh \
		scripts/compat/run-gotests.sh \
		scripts/cpe-check.sh \
		scripts/cpe-check_test.sh \
		scripts/dedup-db-matrix.sh \
		scripts/dedup-db-matrix_test.sh \
		scripts/docker-publish.sh \
		scripts/docker-publish_test.sh \
		scripts/docker-sbom_test.sh \
		scripts/docker-smoke-build.sh \
		scripts/docker-smoke-test.sh \
		scripts/fmt-go-imports.sh \
		scripts/fuzz.sh \
		scripts/go-test-shard.sh \
		scripts/go-test-shard_test.sh \
		scripts/jsonschema-release.sh \
		scripts/lint-jsonschema.sh \
		scripts/lint-jsonschemer.sh \
		scripts/publish-clickhouse-source.sh \
		scripts/publish-clickhouse-source_test.sh \
		scripts/release-checks_test.sh \
		scripts/release-notes.sh \
		scripts/release-notes_test.sh \
		scripts/release-verify.sh \
		scripts/repology-check.sh \
		scripts/repology-check_test.sh \
		scripts/run-script-tests.sh \
		scripts/run-script-tests_test.sh \
		scripts/test-install-sh.sh \
		scripts/verify-docker-release.sh \
		scripts/verify-schema-asset.sh \
		tools/antlr4.sh \
		tools/ml/scripts/colorize.bash \
		tools/ml/scripts/step.bash \
		tools/vacuum/vacuum.sh

.PHONY: lint-shell-site
lint-shell-site: ## Check the site's shell scripts with the pinned ShellCheck release.
	@.devcontainer/shellcheck.sh \
		site/examples/inspect/capture-changes.sh \
		site/scripts/check-min-version.sh \
		site/scripts/push-gh-cards.sh \
		site/scripts/stage-jsonschema.sh \
		site/scripts/screencap/screencap-terminal.sh

# ---- Release tooling (local checks; CI runs the real release) -------------

.PHONY: goreleaser-verify-config
goreleaser-verify-config: ## Validate the goreleaser config files (no build/publish).
	@# Requires goreleaser: https://goreleaser.com/install/
	goreleaser check -f .goreleaser.yml
	goreleaser check -f .goreleaser-darwin.yml
	goreleaser check -f .goreleaser-linux-amd64.yml
	goreleaser check -f .goreleaser-linux-arm64.yml
	goreleaser check -f .goreleaser-windows.yml
	goreleaser check -f .goreleaser-docker.yml

.PHONY: goreleaser-build-local-arch
goreleaser-build-local-arch: ## Build via goreleaser for the local arch (snapshot; no publish).
	@# Uses --snapshot (no git tag required) and --single-target (current platform
	@# only), with the platform-specific config since .goreleaser.yml expects
	@# prebuilt binaries. Local smoke test only; proves little about how the CI
	@# release pipeline behaves.
ifeq ($(shell uname -s),Darwin)
	goreleaser build --snapshot --clean --single-target -f .goreleaser-darwin.yml
else ifeq ($(shell uname -s),Linux)
  ifeq ($(shell uname -m),aarch64)
	goreleaser build --snapshot --clean --single-target -f .goreleaser-linux-arm64.yml
  else
	goreleaser build --snapshot --clean --single-target -f .goreleaser-linux-amd64.yml
  endif
else
	goreleaser build --snapshot --clean --single-target -f .goreleaser-windows.yml
endif

# ---- Dev container (run on the host) --------------------------------------
#
# Wrappers around the Dev Container CLI (https://github.com/devcontainers/cli);
# see docs/DEVELOPER.md#dev-container. --mount-git-worktree-common-dir lets git
# work inside the container when this checkout is a worktree (with relative
# paths); in a regular clone it does nothing.

# Silence Docker's "What's next" hints, which the host docker CLI prints after
# an interactive exec or a failed command. The CLI passes its environment on to
# the docker commands it runs.
devcontainer-up devcontainer-rebuild devcontainer-shell devcontainer-down: export DOCKER_CLI_HINTS := false

.PHONY: devcontainer-up
devcontainer-up: ## Start the dev container, reusing an existing one.
	devcontainer up --mount-git-worktree-common-dir

.PHONY: devcontainer-rebuild
devcontainer-rebuild: ## Recreate the dev container from scratch (cache volumes survive).
	devcontainer up --mount-git-worktree-common-dir --remove-existing-container

.PHONY: devcontainer-shell
devcontainer-shell: ## Open a shell in the running dev container.
	devcontainer exec bash

.PHONY: devcontainer-down
devcontainer-down: ## Stop and remove the dev container (cache volumes survive).
	@# The CLI has no "down" command; it finds its container by this label.
	@ids=$$(docker ps -aq --filter label=devcontainer.local_folder=$(CURDIR)); \
		if [ -n "$$ids" ]; then docker rm -f $$ids; else echo "No dev container for $(CURDIR)."; fi

# ---- Site (sq.io) ---------------------------------------------------------

.PHONY: site-local
site-local: ## Start the local sq.io dev server (delegates to site/Makefile).
	@# See site/Makefile and site/AGENTS.md for the full set of site targets.
	$(MAKE) -C site site-local

# ---- Models ---------------------------------------------------------------

.PHONY: ml
ml: ## List the targets that train and evaluate sq's models (delegates to tools/ml/Makefile).
	@# Run them from tools/ml. See tools/ml/README.md.
	@$(MAKE) --no-print-directory -C tools/ml help
