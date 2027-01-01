# -----------------------------------------------------------------------------------------------------------
# Common Makefile for the model tools of sq
# -----------------------------------------------------------------------------------------------------------
# What every model needs: help, checks, dependencies, tests and lint. The Makefile includes this and adds the
# targets of each model.
#
# By convention, as in site/:
#  - targets for users are named 'target-name', and have a .PHONY line with a "##" comment, which
#    `make help` shows
#  - targets used by other targets are named 'target_name', with no "##" comment
# -----------------------------------------------------------------------------------------------------------

# Default target
.PHONY: all
all: help

# Default shell to use
SHELL := /bin/bash

# Import so we can use the log functions
LOGGER := source scripts/log.bash &&

# Run a command as a step: $(STEP) "Doing it" "Did it" command args
STEP := $(SHELL) scripts/step.bash

# Oldest uv known to read uv.lock
UV_MIN_VERSION := 0.8.0

# golangci-lint to use. The default builds the version pinned in tools/golangci-lint from source.
GOLANGCI_LINT ?= go tool -modfile=../golangci-lint/go.mod golangci-lint

# -----------------------------------------------------------------------------------------------------------
# Help (default target)
# -----------------------------------------------------------------------------------------------------------

.PHONY: help ## Show this help message
help:
	@$(LOGGER) log_separator
	@$(LOGGER) log_banner
	@$(LOGGER) log_info "Available make targets:"
	@echo ""
	@$(LOGGER) grep -hE '^.PHONY: .*?## .*$$' $(MAKEFILE_LIST) | sort | \
		awk -v blue="$$(printf "$$BLUE")" -v dim="$$(printf "$$DIM")" -v reset="$$(printf "$$RESET")" \
		'BEGIN {FS = ".PHONY: | ## "}; {printf "   %s%-14s%s %s- %s%s\n", blue, $$2, reset, dim, $$3, reset}'
	@echo ""
	@$(LOGGER) log_info "Quick start"
	@echo ""
	@$(LOGGER) log_indent log "make check && make header-train && make header-eval"
	@echo ""
	@$(LOGGER) log_dim "New to this? TUTORIAL.md walks you through it."

# -----------------------------------------------------------------------------------------------------------
# Check the tools
# -----------------------------------------------------------------------------------------------------------

.PHONY: check ## Check that everything needed is installed. Changes nothing.
check: check_header check_go check_git check_uv check_packages check_data
	@echo ""
	@$(LOGGER) log_success "Tooling check passed"

.PHONY: check_header
check_header:
	@$(LOGGER) log_separator
	@$(LOGGER) log_info "Checking dependencies"
	@echo ""

# An older Go downloads the version that go.mod names, unless that's turned off, so ask Go which one it uses.
.PHONY: check_go
check_go:
	@if ! command -v go >/dev/null 2>&1; then \
		$(LOGGER) log_indent log_error "Go is not installed. Get it from https://go.dev/dl/"; \
		exit 1; \
	fi; \
	if ! GO_VERSION=$$(go env GOVERSION 2>&1); then \
		$(LOGGER) log_indent log_error "Go can't build this module: $$GO_VERSION"; \
		exit 1; \
	fi; \
	$(LOGGER) log_indent log_success "Go $${GO_VERSION#go}"

.PHONY: check_git
check_git:
	@if ! command -v git >/dev/null 2>&1; then \
		$(LOGGER) log_indent log_error "Git is not installed. Get it from https://git-scm.com"; \
		exit 1; \
	fi; \
	$(LOGGER) log_indent log_success "Git $$(git --version | cut -d' ' -f3)"

.PHONY: check_uv
check_uv:
	@if ! command -v uv >/dev/null 2>&1; then \
		$(LOGGER) log_indent log_error "uv is not installed. Run: brew install uv"; \
		$(LOGGER) log_indent log_dim "Without Homebrew: https://docs.astral.sh/uv/getting-started/installation/"; \
		exit 1; \
	fi; \
	UV_VERSION=$$(uv --version | cut -d' ' -f2); \
	if [ "$$(printf '%s\n%s\n' "$(UV_MIN_VERSION)" "$$UV_VERSION" | sort -V | head -n1)" != "$(UV_MIN_VERSION)" ]; then \
		$(LOGGER) log_indent log_error "uv $$UV_VERSION is too old. Install $(UV_MIN_VERSION) or later."; \
		exit 1; \
	fi; \
	$(LOGGER) log_indent log_success "uv $$UV_VERSION"

# Packages and data that aren't there yet are fine: the targets that need them get them.
.PHONY: check_packages
check_packages:
	@if uv sync --locked --check --no-python-downloads >/dev/null 2>&1; then \
		$(LOGGER) log_indent log_success "Python packages match uv.lock"; \
	else \
		$(LOGGER) log_indent log_warning "Python packages aren't installed yet. Training installs them, or run: make deps"; \
	fi

# -----------------------------------------------------------------------------------------------------------
# Dependencies
# -----------------------------------------------------------------------------------------------------------

.PHONY: deps ## Install the Python packages in .venv, and download the Go modules
deps: check_header check_go check_uv
	@$(STEP) "Installing the Python packages" "Python packages are installed" uv sync --locked
	@$(STEP) "Downloading the Go modules" "Go modules are downloaded" go mod download
	@echo ""
	@$(LOGGER) log_success "Dependencies are ready"

# -----------------------------------------------------------------------------------------------------------
# Tests and lint
# -----------------------------------------------------------------------------------------------------------

.PHONY: test ## Test the tools. Needs no data.
test:
	@$(LOGGER) log_separator
	@$(LOGGER) log_info "Testing the tools"
	@echo ""
	@set -o pipefail; go test -v ./... 2>&1 | $(SHELL) scripts/colorize.bash
	@echo ""
	@$(LOGGER) log_success "Tests passed"

.PHONY: lint ## Check the Go code and its module
lint:
	@$(LOGGER) log_separator
	@$(LOGGER) log_info "Checking the Go code"
	@echo ""
	@$(STEP) "Checking go.mod and go.sum" "go.mod and go.sum are tidy" go mod tidy -diff
	@$(STEP) "Running golangci-lint" "golangci-lint finds no issues" \
		$(GOLANGCI_LINT) run --config ../../.golangci.yml ./...
	@echo ""
	@$(LOGGER) log_success "Lint passed"

.PHONY: clean ## Delete what training and evaluating leave in .data/work. Keeps the downloads.
clean:
	@$(LOGGER) log_separator
	@$(LOGGER) log_info "Cleaning up"
	@echo ""
	@rm -rf .data/work
	@$(LOGGER) log_indent log_success "Deleted .data/work"
	@echo ""
	@$(LOGGER) log_success "Clean complete"
