.DEFAULT_GOAL := help

CARGO ?= cargo
GO ?= go
GOFMT ?= gofmt
NPM ?= npm
PYTHON ?= python3
PACKAGE_FLAGS ?=
PYTHON_PACKAGE_FLAGS ?=
DEV_ROOT ?= .cache/dev
SCHEMA_DIR ?= schemas/nexus.cua.v1
PRODUCT_VERSION := $(shell $(PYTHON) -c 'import pathlib,re; print(re.search(r"(?m)^version = \"([^\"]+)\"$$", pathlib.Path("Cargo.toml").read_text()).group(1))')
PACKAGE_ROOT := $(abspath target/package)
PROTOCOL_PACKAGE := $(PACKAGE_ROOT)/nexus-cua-protocol-$(PRODUCT_VERSION)
RUNTIME_PACKAGE := $(PACKAGE_ROOT)/nexus-cua-runtime-$(PRODUCT_VERSION)
PLATFORM_PACKAGE := $(PACKAGE_ROOT)/nexus-cua-platform-$(PRODUCT_VERSION)
TRANSPORT_PACKAGE := $(PACKAGE_ROOT)/nexus-cua-transport-$(PRODUCT_VERSION)
CLI_PACKAGE := $(PACKAGE_ROOT)/nexus-cua-$(PRODUCT_VERSION)
MCP_PACKAGE := $(PACKAGE_ROOT)/nexus-cua-mcp-$(PRODUCT_VERSION)
PROVIDER_PACKAGE := $(PACKAGE_ROOT)/nexus-cua-provider-$(PRODUCT_VERSION)
NATIVE_HARNESS_MANIFEST := tools/native-harness/Cargo.toml
NATIVE_ENDPOINT ?=
NATIVE_TOKEN_FILE ?=
NATIVE_SERVICE_PID ?=
NATIVE_RUNNER_MANIFEST ?=
NATIVE_STATE_FILE ?= target/native-evidence/restart.json
NATIVE_SOAK_PROFILE ?= diagnostic
NATIVE_SOAK_FLAGS ?=
NATIVE_BENCHMARK_FLAGS ?=
NATIVE_FAULT_MODE ?= preflight
NATIVE_FAULT_FLAGS ?=
NATIVE_PERMISSION_FLAGS ?=
NATIVE_EVIDENCE_DIR ?= target/native-evidence
NATIVE_SOURCE_REVISION ?=
NATIVE_RUNTIME_SHA256 ?=
NATIVE_EVIDENCE_CLASS ?= diagnostic
NATIVE_EVIDENCE_FLAGS ?=
CODEX_RUNTIME ?=
CODEX_SOURCE_REVISION ?=
CODEX_RUNNER_MANIFEST ?= benchmarks/runners/macos-apple-silicon.json
CODEX_OUTPUT ?= target/codex-evidence/macos/codex-acceptance-summary.json
CODEX_TOOL_SCHEMA ?=
CODEX_SKILL ?=
CODEX_PROVIDER_IDENTITY ?=
CODEX_AUTHORITY_SCOPE ?=
CODEX_COMMAND ?=
CODEX_PRODUCT_VERSION ?= $(PRODUCT_VERSION)
CODEX_TIMEOUT_SECONDS ?= 900
FIXTURE_CONFIGURATION ?= debug
REMOTE_SOURCE_REVISION ?=
REMOTE_EVIDENCE_FILE ?= target/remote-evidence/summary.json
REMOTE_FRAME_BYTES ?= 65536

.PHONY: help install dev run doctor build release mcp-build package package-verify check fmt format lint test smoke schema schema-write schema-check skill-write skill-check docs workflow-check sdk-check go-check python-check typescript-check python-package-verify release-tools-check remote-validate native-harness-check stage stage-check stage-test-macos live-chart-check live-chart-macos live-chart-test-macos live-frame-test-macos native-fixture-macos native-validate native-benchmark native-soak native-fault native-permission native-evidence codex-acceptance native-restart-prepare native-restart-verify clean

help: ## Show available commands
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n\nTargets:\n"} /^[a-zA-Z_-]+:.*?##/ { printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

install: ## Fetch pinned Rust dependencies
	$(CARGO) fetch --locked

dev: ## Start an isolated debug service (Ctrl-C to stop)
	@echo "Starting Nexus Computer Use development service"
	@echo "State: $(DEV_ROOT)"
	$(CARGO) run --package nexus-cua -- --log-level debug serve --dev-root "$(DEV_ROOT)"

run: ## Run the CLI; pass ARGS='doctor'
	$(CARGO) run --package nexus-cua -- $(ARGS)

doctor: ## Inspect native driver capabilities and permissions
	$(CARGO) run --package nexus-cua -- doctor

build: ## Build the complete workspace
	$(CARGO) build --workspace

release: ## Build an optimized service binary
	$(CARGO) build --workspace --release

mcp-build: ## Build the optimized local MCP adapter
	$(CARGO) build --release --locked --package nexus-cua --bin nexuscua

package: ## Build publishable crate source archives
	$(CARGO) package --workspace --no-verify --locked $(PACKAGE_FLAGS)

package-verify: package ## Compile each archive against this workspace's packaged dependencies
	rm -rf "$(PROTOCOL_PACKAGE)" "$(RUNTIME_PACKAGE)" "$(PLATFORM_PACKAGE)" \
		"$(TRANSPORT_PACKAGE)" "$(CLI_PACKAGE)" "$(MCP_PACKAGE)" "$(PROVIDER_PACKAGE)"
	tar -xzf "$(PACKAGE_ROOT)/nexus-cua-protocol-$(PRODUCT_VERSION).crate" -C "$(PACKAGE_ROOT)"
	tar -xzf "$(PACKAGE_ROOT)/nexus-cua-runtime-$(PRODUCT_VERSION).crate" -C "$(PACKAGE_ROOT)"
	tar -xzf "$(PACKAGE_ROOT)/nexus-cua-platform-$(PRODUCT_VERSION).crate" -C "$(PACKAGE_ROOT)"
	tar -xzf "$(PACKAGE_ROOT)/nexus-cua-transport-$(PRODUCT_VERSION).crate" -C "$(PACKAGE_ROOT)"
	tar -xzf "$(PACKAGE_ROOT)/nexus-cua-$(PRODUCT_VERSION).crate" -C "$(PACKAGE_ROOT)"
	tar -xzf "$(PACKAGE_ROOT)/nexus-cua-mcp-$(PRODUCT_VERSION).crate" -C "$(PACKAGE_ROOT)"
	tar -xzf "$(PACKAGE_ROOT)/nexus-cua-provider-$(PRODUCT_VERSION).crate" -C "$(PACKAGE_ROOT)"
	cp Cargo.lock "$(PROTOCOL_PACKAGE)/Cargo.lock"
	$(CARGO) check --manifest-path "$(PROTOCOL_PACKAGE)/Cargo.toml" --offline
	$(CARGO) check --manifest-path "$(PROTOCOL_PACKAGE)/Cargo.toml" --locked --offline
	cp Cargo.lock "$(RUNTIME_PACKAGE)/Cargo.lock"
	$(CARGO) check --manifest-path "$(RUNTIME_PACKAGE)/Cargo.toml" --offline \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"'
	$(CARGO) check --manifest-path "$(RUNTIME_PACKAGE)/Cargo.toml" --locked --offline \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"'
	cp Cargo.lock "$(PLATFORM_PACKAGE)/Cargo.lock"
	$(CARGO) check --manifest-path "$(PLATFORM_PACKAGE)/Cargo.toml" --offline \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"'
	$(CARGO) check --manifest-path "$(PLATFORM_PACKAGE)/Cargo.toml" --locked --offline \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"'
	cp Cargo.lock "$(TRANSPORT_PACKAGE)/Cargo.lock"
	$(CARGO) check --manifest-path "$(TRANSPORT_PACKAGE)/Cargo.toml" --offline \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"'
	$(CARGO) check --manifest-path "$(TRANSPORT_PACKAGE)/Cargo.toml" --locked --offline \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"'
	cp Cargo.lock "$(MCP_PACKAGE)/Cargo.lock"
	$(CARGO) check --manifest-path "$(MCP_PACKAGE)/Cargo.toml" --offline \
		--config 'patch.crates-io.nexus-cua-platform.path="$(PLATFORM_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-transport.path="$(TRANSPORT_PACKAGE)"'
	$(CARGO) check --manifest-path "$(MCP_PACKAGE)/Cargo.toml" --locked --offline \
		--config 'patch.crates-io.nexus-cua-platform.path="$(PLATFORM_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-transport.path="$(TRANSPORT_PACKAGE)"'
	cp Cargo.lock "$(PROVIDER_PACKAGE)/Cargo.lock"
	$(CARGO) check --manifest-path "$(PROVIDER_PACKAGE)/Cargo.toml" --offline \
		--config 'patch.crates-io.nexus-cua-mcp.path="$(MCP_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-platform.path="$(PLATFORM_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-transport.path="$(TRANSPORT_PACKAGE)"'
	$(CARGO) check --manifest-path "$(PROVIDER_PACKAGE)/Cargo.toml" --locked --offline \
		--config 'patch.crates-io.nexus-cua-mcp.path="$(MCP_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-platform.path="$(PLATFORM_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-transport.path="$(TRANSPORT_PACKAGE)"'
	cp Cargo.lock "$(CLI_PACKAGE)/Cargo.lock"
	$(CARGO) check --manifest-path "$(CLI_PACKAGE)/Cargo.toml" --offline \
		--config 'patch.crates-io.nexus-cua-mcp.path="$(MCP_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-provider.path="$(PROVIDER_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-platform.path="$(PLATFORM_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-transport.path="$(TRANSPORT_PACKAGE)"'
	$(CARGO) check --manifest-path "$(CLI_PACKAGE)/Cargo.toml" --locked --offline \
		--config 'patch.crates-io.nexus-cua-mcp.path="$(MCP_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-provider.path="$(PROVIDER_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-platform.path="$(PLATFORM_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-protocol.path="$(PROTOCOL_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-runtime.path="$(RUNTIME_PACKAGE)"' \
		--config 'patch.crates-io.nexus-cua-transport.path="$(TRANSPORT_PACKAGE)"'

check: fmt lint test schema-check skill-check docs workflow-check release-tools-check native-harness-check sdk-check live-chart-check stage-check ## Run the local quality gate

fmt: ## Check Rust formatting without changing files
	$(CARGO) fmt --all -- --check

format: ## Format Rust source files
	$(CARGO) fmt --all

lint: ## Run Clippy across all targets with warnings denied
	$(CARGO) clippy --workspace --all-targets -- -D warnings

test: ## Run workspace unit, contract, and integration tests
	$(CARGO) test --workspace

smoke: ## Exercise the native local IPC service end to end
	$(CARGO) test --package nexus-cua-transport --test local_ipc

schema: ## Print the versioned request and response JSON schemas
	$(CARGO) run --quiet --package nexus-cua -- schema

schema-write: ## Regenerate committed protocol schemas
	$(CARGO) run --quiet --package nexus-cua -- schema --output-dir "$(SCHEMA_DIR)"

schema-check: ## Fail when committed protocol schemas drift
	@schema_tmp=$$(mktemp -d); \
	trap 'rm -rf "$$schema_tmp"' EXIT; \
	$(CARGO) run --quiet --package nexus-cua -- schema --output-dir "$$schema_tmp"; \
	diff -ru "$(SCHEMA_DIR)" "$$schema_tmp"

skill-write: ## Regenerate host-specific Skills from the canonical catalogue
	$(PYTHON) scripts/generate_skills.py

skill-check: ## Fail when the catalogue or generated CLI/MCP Skills drift
	$(PYTHON) scripts/generate_skills.py --check

docs: ## Validate local Markdown paths and anchors
	$(PYTHON) scripts/check_markdown_links.py

workflow-check: ## Require every external GitHub Action to use an exact commit
	$(PYTHON) scripts/check_workflow_actions.py

sdk-check: go-check python-check typescript-check ## Validate official Go, Python, and TypeScript clients

go-check: ## Format, vet, and test the official Go client
	@test -z "$$($(GOFMT) -l sdk/go)" || ($(GOFMT) -l sdk/go >&2; exit 1)
	cd sdk/go && $(GO) mod verify
	cd sdk/go && $(GO) vet ./...
	cd sdk/go && $(GO) test ./...

python-check: ## Compile and test the official Python client
	PYTHONPATH=sdk/python/src $(PYTHON) -m compileall -q \
		sdk/python/src sdk/python/tests sdk/python/examples
	PYTHONPATH=sdk/python/src $(PYTHON) -m unittest discover -s sdk/python/tests -v

typescript-check: ## Type-check and test the official zero-runtime-dependency Node client
	cd sdk/typescript && $(NPM) ci --ignore-scripts
	cd sdk/typescript && $(NPM) run check

release-tools-check: ## Test fail-closed release-candidate helpers
	$(PYTHON) -m compileall -q \
		scripts/release_candidate.py scripts/test_release_candidate.py \
		scripts/run_codex_acceptance scripts/test_codex_acceptance.py \
		scripts/package_channels.py scripts/test_package_channels.py \
		scripts/package_release.py scripts/test_package_release.py \
		scripts/check_workflow_actions.py scripts/test_workflow_actions.py
	$(PYTHON) -m unittest discover -s scripts -p 'test_*.py' -v

remote-validate: ## Run two-process mTLS gateway conformance and write sanitized evidence
	@test -n "$(REMOTE_SOURCE_REVISION)" || (echo "REMOTE_SOURCE_REVISION is required" >&2; exit 2)
	mkdir -p "$(dir $(REMOTE_EVIDENCE_FILE))"
	$(CARGO) run --quiet --locked --package nexus-cua-remote-harness -- \
		run --source-revision "$(REMOTE_SOURCE_REVISION)" \
		--output "$(REMOTE_EVIDENCE_FILE)" --max-frame-bytes "$(REMOTE_FRAME_BYTES)"

python-package-verify: ## Build the Python wheel from the declared package metadata
	rm -rf target/python-package
	$(PYTHON) -m pip wheel --no-deps $(PYTHON_PACKAGE_FLAGS) \
		--wheel-dir target/python-package sdk/python

native-harness-check: ## Format, lint, and test the standalone native validation harness
	$(CARGO) fmt --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- --check
	$(CARGO) clippy --manifest-path "$(NATIVE_HARNESS_MANIFEST)" --all-targets --locked -- -D warnings
	$(CARGO) test --manifest-path "$(NATIVE_HARNESS_MANIFEST)" --locked

stage: ## Build the macOS pointer and annotation helper
	assist/stage/build.sh target/stage/nexuscua-stage

stage-check: ## Compile the helper and exercise its Go client without opening windows
	@if [ "$$(uname -s)" = Darwin ]; then assist/stage/build.sh target/stage-check/nexuscua-stage; fi
	cd sdk/go && $(GO) test ./assist/... -count=1

stage-test-macos: stage ## Draw real marks on an unlocked macOS desktop
	cd sdk/go && NEXUS_CUA_STAGE="$(abspath target/stage/nexuscua-stage)" $(GO) test ./assist -run '^TestNativeStage$$' -v -count=1

live-chart-check: ## Check the macOS host and offline inputs without opening a desktop session
	@if [ "$$(uname -s)" = Darwin ]; then tools/live-assist/run.sh --check; fi

live-chart-macos: ## Open the interactive chart lab and a dedicated sidecar
	tools/live-assist/run.sh

live-chart-test-macos: ## Exercise real chart changes on an unlocked macOS desktop
	tools/live-assist/run.sh --self-test

live-frame-test-macos: ## Verify local image changes inside the dedicated test chart (Go 1.24+)
	tools/live-assist/run.sh --frame-test

native-fixture-macos: ## Build the deterministic AppKit fixture application
	fixtures/native/macos/build.sh "$(FIXTURE_CONFIGURATION)"

native-validate: ## Run fixture validation; set NATIVE_ENDPOINT and NATIVE_TOKEN_FILE
	@test -n "$(NATIVE_ENDPOINT)" || (echo "NATIVE_ENDPOINT is required" >&2; exit 2)
	@test -n "$(NATIVE_TOKEN_FILE)" || (echo "NATIVE_TOKEN_FILE is required" >&2; exit 2)
	$(CARGO) run --quiet --locked --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- \
		--endpoint "$(NATIVE_ENDPOINT)" --token-file "$(NATIVE_TOKEN_FILE)" validate

native-benchmark: ## Benchmark the native fixture against a maintained runner manifest
	@test -n "$(NATIVE_ENDPOINT)" || (echo "NATIVE_ENDPOINT is required" >&2; exit 2)
	@test -n "$(NATIVE_TOKEN_FILE)" || (echo "NATIVE_TOKEN_FILE is required" >&2; exit 2)
	@test -n "$(NATIVE_RUNNER_MANIFEST)" || (echo "NATIVE_RUNNER_MANIFEST is required" >&2; exit 2)
	$(CARGO) run --quiet --release --locked --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- \
		--endpoint "$(NATIVE_ENDPOINT)" --token-file "$(NATIVE_TOKEN_FILE)" benchmark \
		--runner-manifest "$(NATIVE_RUNNER_MANIFEST)" $(NATIVE_BENCHMARK_FLAGS)

native-soak: ## Run a diagnostic, idle, engineering, or release native soak
	@test -n "$(NATIVE_ENDPOINT)" || (echo "NATIVE_ENDPOINT is required" >&2; exit 2)
	@test -n "$(NATIVE_TOKEN_FILE)" || (echo "NATIVE_TOKEN_FILE is required" >&2; exit 2)
	@test -n "$(NATIVE_SERVICE_PID)" || (echo "NATIVE_SERVICE_PID is required" >&2; exit 2)
	@test -n "$(NATIVE_RUNNER_MANIFEST)" || (echo "NATIVE_RUNNER_MANIFEST is required" >&2; exit 2)
	$(CARGO) run --quiet --release --locked --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- \
		--endpoint "$(NATIVE_ENDPOINT)" --token-file "$(NATIVE_TOKEN_FILE)" soak \
		--profile "$(NATIVE_SOAK_PROFILE)" --service-pid "$(NATIVE_SERVICE_PID)" \
		--runner-manifest "$(NATIVE_RUNNER_MANIFEST)" $(NATIVE_SOAK_FLAGS)

native-fault: ## Run a controlled preflight or post-dispatch provider fault probe
	@test -n "$(NATIVE_ENDPOINT)" || (echo "NATIVE_ENDPOINT is required" >&2; exit 2)
	@test -n "$(NATIVE_TOKEN_FILE)" || (echo "NATIVE_TOKEN_FILE is required" >&2; exit 2)
	$(CARGO) run --quiet --release --locked --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- \
		--endpoint "$(NATIVE_ENDPOINT)" --token-file "$(NATIVE_TOKEN_FILE)" \
		fault "$(NATIVE_FAULT_MODE)" $(NATIVE_FAULT_FLAGS)

native-permission: ## Run a permission/protected-target probe using NATIVE_PERMISSION_FLAGS
	@test -n "$(NATIVE_ENDPOINT)" || (echo "NATIVE_ENDPOINT is required" >&2; exit 2)
	@test -n "$(NATIVE_TOKEN_FILE)" || (echo "NATIVE_TOKEN_FILE is required" >&2; exit 2)
	@test -n "$(NATIVE_PERMISSION_FLAGS)" || (echo "NATIVE_PERMISSION_FLAGS is required" >&2; exit 2)
	$(CARGO) run --quiet --release --locked --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- \
		--endpoint "$(NATIVE_ENDPOINT)" --token-file "$(NATIVE_TOKEN_FILE)" \
		permission $(NATIVE_PERMISSION_FLAGS)

native-evidence: ## Aggregate raw native reports into one release-gate summary
	@test -n "$(NATIVE_RUNNER_MANIFEST)" || (echo "NATIVE_RUNNER_MANIFEST is required" >&2; exit 2)
	@test -n "$(NATIVE_SOURCE_REVISION)" || (echo "NATIVE_SOURCE_REVISION is required" >&2; exit 2)
	@test -n "$(NATIVE_RUNTIME_SHA256)" || (echo "NATIVE_RUNTIME_SHA256 is required" >&2; exit 2)
	$(CARGO) run --quiet --release --locked --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- \
		evidence --evidence-dir "$(NATIVE_EVIDENCE_DIR)" \
		--runner-manifest "$(NATIVE_RUNNER_MANIFEST)" \
		--source-revision "$(NATIVE_SOURCE_REVISION)" \
		--runtime-sha256 "$(NATIVE_RUNTIME_SHA256)" \
		--required-class "$(NATIVE_EVIDENCE_CLASS)" $(NATIVE_EVIDENCE_FLAGS)

codex-acceptance: ## Run the single fail-closed macOS Codex acceptance harness
	@test -n "$(CODEX_RUNTIME)" || (echo "CODEX_RUNTIME is required" >&2; exit 2)
	@test -n "$(CODEX_SOURCE_REVISION)" || (echo "CODEX_SOURCE_REVISION is required" >&2; exit 2)
	@test -n "$(CODEX_TOOL_SCHEMA)" || (echo "CODEX_TOOL_SCHEMA is required" >&2; exit 2)
	@test -n "$(CODEX_SKILL)" || (echo "CODEX_SKILL is required" >&2; exit 2)
	@test -n "$(CODEX_PROVIDER_IDENTITY)" || (echo "CODEX_PROVIDER_IDENTITY is required" >&2; exit 2)
	@test -n "$(CODEX_AUTHORITY_SCOPE)" || (echo "CODEX_AUTHORITY_SCOPE is required" >&2; exit 2)
	@test -n "$(CODEX_COMMAND)" || (echo "CODEX_COMMAND is required" >&2; exit 2)
	$(PYTHON) scripts/run_codex_acceptance \
		--runtime "$(CODEX_RUNTIME)" \
		--runner-manifest "$(CODEX_RUNNER_MANIFEST)" \
		--source-revision "$(CODEX_SOURCE_REVISION)" \
		--output "$(CODEX_OUTPUT)" \
		--tool-schema "$(CODEX_TOOL_SCHEMA)" \
		--skill "$(CODEX_SKILL)" \
		--provider-identity "$(CODEX_PROVIDER_IDENTITY)" \
		--authority-scope "$(CODEX_AUTHORITY_SCOPE)" \
		--product-version "$(CODEX_PRODUCT_VERSION)" \
		--timeout-seconds "$(CODEX_TIMEOUT_SECONDS)" \
		--codex-command "$(CODEX_COMMAND)"

native-restart-prepare: ## Prepare a live session/artifact before an orchestrated sidecar restart
	@test -n "$(NATIVE_ENDPOINT)" || (echo "NATIVE_ENDPOINT is required" >&2; exit 2)
	@test -n "$(NATIVE_TOKEN_FILE)" || (echo "NATIVE_TOKEN_FILE is required" >&2; exit 2)
	$(CARGO) run --quiet --release --locked --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- \
		--endpoint "$(NATIVE_ENDPOINT)" --token-file "$(NATIVE_TOKEN_FILE)" \
		restart-prepare --state-file "$(NATIVE_STATE_FILE)"

native-restart-verify: ## Verify old session/artifact state after sidecar restart
	@test -n "$(NATIVE_ENDPOINT)" || (echo "NATIVE_ENDPOINT is required" >&2; exit 2)
	@test -n "$(NATIVE_TOKEN_FILE)" || (echo "NATIVE_TOKEN_FILE is required" >&2; exit 2)
	$(CARGO) run --quiet --release --locked --manifest-path "$(NATIVE_HARNESS_MANIFEST)" -- \
		--endpoint "$(NATIVE_ENDPOINT)" --token-file "$(NATIVE_TOKEN_FILE)" \
		restart-verify --state-file "$(NATIVE_STATE_FILE)"

clean: ## Remove Rust build output only
	$(CARGO) clean
