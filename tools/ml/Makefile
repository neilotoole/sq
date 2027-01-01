# -----------------------------------------------------------------------------------------------------------
# Makefile for the tools that train and evaluate the models in sq
# -----------------------------------------------------------------------------------------------------------
# Building and testing sq needs none of this. Run it from this directory, tools/ml:
#
#   make check         - is everything installed?
#   make header-train  - train the model that detects a header row
#   make header-eval   - compare it with the one in the last commit
#
# See TUTORIAL.md for a walkthrough and README.md for the details. Common.make has the targets that every
# model shares: help, check, deps, test, lint and clean.
# -----------------------------------------------------------------------------------------------------------

include Common.make

# -----------------------------------------------------------------------------------------------------------
# The header model: does a CSV, TSV or Excel file start with a header row?
# -----------------------------------------------------------------------------------------------------------

# What header-eval compares the model with: the one in this commit
MODEL_BASE ?= HEAD

HEADER_MODEL := internal/headerdetect/model.json
HEADER_TOOL := .data/work/header
# The test files, by the names in data.json, so that a file of an older snapshot isn't used.
HEADER_TESTS := $(sort $(addprefix .data/,$(shell sed -n 's/.*"name": "\(.*-test\.jsonl\.gz\)",/\1/p' header/data.json)))

.PHONY: header-data ## Download the data of the header model (410 MB), and check it
header-data:
	@$(LOGGER) log_separator
	@$(LOGGER) log_info "Getting the data of the header model"
	@echo ""
	@$(MAKE) --no-print-directory header_data
	@echo ""
	@$(LOGGER) log_success "Data is in .data"

.PHONY: header-train ## Train the header model, and write it to internal/headerdetect/model.json
header-train:
	@$(LOGGER) log_separator
	@$(LOGGER) log_info "Training the header model"
	@echo ""
	@$(MAKE) --no-print-directory check_go check_uv
	@$(STEP) "Installing the Python packages" "Python packages are installed" uv sync --locked
	@$(MAKE) --no-print-directory header_data
	@uv run --no-sync python header/train.py
	@echo ""
	@$(LOGGER) log_success "The model is trained"
	@$(LOGGER) log_dim "   Compare it with the committed one: $${RESET}$${WHITE}make header-eval"

# Only the report goes to stdout, so that `make header-eval | pbcopy` copies just its Markdown.
.PHONY: header-eval ## Compare the header model with the one at MODEL_BASE (default HEAD)
header-eval:
	@{ $(LOGGER) log_separator; log_info "Comparing the header model with $(MODEL_BASE)"; echo ""; } >&2
	@mkdir -p .data/work
	@if ! git show "$(MODEL_BASE):$(HEADER_MODEL)" > .data/work/base-model.json 2>/dev/null; then \
		{ $(LOGGER) log_indent log_error "Git has no $(HEADER_MODEL) at MODEL_BASE=$(MODEL_BASE)"; } >&2; \
		exit 1; \
	fi
	@$(MAKE) --no-print-directory header_data >&2
	@$(HEADER_TOOL) eval -model "$(MODEL_BASE)=.data/work/base-model.json" \
		-model "working=../../$(HEADER_MODEL)" $(HEADER_TESTS)
	@{ echo ""; $(LOGGER) log_success "The evaluation is complete"; } >&2

# Builds the tool, and has it download and check the data.
.PHONY: header_data
header_data:
	@mkdir -p .data/work
	@$(STEP) "Building the tools" "Tools are built" go build -o $(HEADER_TOOL) ./header
	@$(HEADER_TOOL) data

.PHONY: check_data
check_data:
	@for name in $$(sed -n 's/.*"name": "\(.*\)",/\1/p' header/data.json); do \
		if [ ! -f ".data/$$name" ]; then \
			$(LOGGER) log_indent log_warning "The data isn't downloaded yet (410 MB). Training gets it, or run: make header-data"; \
			exit 0; \
		fi; \
	done; \
	$(LOGGER) log_indent log_success "The data is downloaded"
