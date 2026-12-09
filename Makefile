GO ?= go
MODULES := yagonode yagomodel yagoproto yagocrawlcontract yagoegress yagopdf yago-crawler
COVER_PROFILE := coverage.out
COVERAGE_MIN ?= 100
COVER_EXCLUDE := /internal/vaulttest/|/test/e2e/|/crawlrpc/
COVERAGE_CHECK := $(CURDIR)/tools/require-exact-coverage

TOOLS_BIN := $(CURDIR)/.toolchain/bin
TOOLS_STAMP := $(TOOLS_BIN)/.installed
GOLANGCI_LINT := $(TOOLS_BIN)/golangci-lint
GO_ARCH_LINT := $(TOOLS_BIN)/go-arch-lint
GOSEC := $(TOOLS_BIN)/gosec
NILAWAY := $(TOOLS_BIN)/nilaway
APIDIFF := $(TOOLS_BIN)/apidiff
GOVULNCHECK := $(TOOLS_BIN)/govulncheck
NILAWAY_BASELINE := $(CURDIR)/tools/nilaway-baseline
API_COMPATIBILITY_BASELINE := $(CURDIR)/tools/api-compatibility-baseline
API_COMPATIBILITY_EXCEPTIONS := $(CURDIR)/tools/api-compatibility-exceptions
TEST_SHUFFLE_SEED := $(shell cat $(CURDIR)/tools/test-shuffle-seed)
FUZZ_SMOKE_TIME ?= 5s

.PHONY: tools proto-tools proto tidy tidy-check fmt fmt-check lint vet gosec nilaway nilaway-ratchet-test api-compatibility api-compatibility-test govulncheck arch race test test-shuffle fuzz-smoke cover coverage-check-test go-module-download-test cover-check build verify compose-images e2e e2e-node e2e-crawler e2e-node-image e2e-crawler-image peer-hash

PROTOC ?= protoc
PROTO_MODULE := github.com/D4rk4/yago/yagocrawlcontract
PROTOC_GEN_GO_VERSION ?= v1.36.6
PROTOC_GEN_GO_GRPC_VERSION ?= v1.5.1

E2E_TIMEOUT ?= 25m
E2E_NODE_IMAGE ?= yago-node:e2e
E2E_CRAWLER_IMAGE ?= yago-crawler:e2e
SOURCE_REVISION ?= unknown
PRODUCT_VERSION ?= $(shell ./tools/product-version)

E2E_CONTAINER_CLI := $(shell command -v docker >/dev/null 2>&1 && echo docker || echo podman)
E2E_RUNTIME_DIR := $(or $(XDG_RUNTIME_DIR),/run/user/$(shell id -u))
E2E_DOCKER_HOST := $(or $(DOCKER_HOST),$(if $(filter docker,$(E2E_CONTAINER_CLI)),unix:///var/run/docker.sock,unix://$(E2E_RUNTIME_DIR)/podman/podman.sock))
E2E_DOCKER_ENV := DOCKER_HOST=$(E2E_DOCKER_HOST) TESTCONTAINERS_RYUK_DISABLED=true

$(TOOLS_STAMP): tools/install tools/install-go-quality tools/tools.lock tools/go-quality-tools.lock
	./tools/install
	@touch $@

tools: $(TOOLS_STAMP)

tidy:
	@set -e; for m in $(MODULES); do \
		echo "==> tidy $$m"; \
		( cd $$m && $(GO) mod tidy ); \
	done

tidy-check:
	@set -e; for m in $(MODULES); do \
		echo "==> tidy-check $$m"; \
		( cd $$m && $(GO) mod tidy -diff ); \
	done

fmt: $(TOOLS_STAMP)
	@set -e; for m in $(MODULES); do \
		echo "==> fmt $$m"; \
		( cd $$m && $(GOLANGCI_LINT) fmt ); \
	done

fmt-check: $(TOOLS_STAMP)
	@set -e; for m in $(MODULES); do \
		echo "==> fmt-check $$m"; \
		( cd $$m && $(GOLANGCI_LINT) fmt --diff ); \
	done

lint: $(TOOLS_STAMP)
	@set -e; for m in $(MODULES); do \
		echo "==> lint $$m"; \
		( cd $$m && $(GOLANGCI_LINT) run ./... ); \
	done

gosec: $(TOOLS_STAMP)
	@set -e; for m in $(MODULES); do \
		echo "==> gosec $$m"; \
		( cd $$m && $(GOSEC) -quiet -exclude-generated \
			-conf=../.gosec.json ./... ); \
	done

nilaway: $(TOOLS_STAMP)
	@./tools/check-nilaway-ratchet $(NILAWAY) $(NILAWAY_BASELINE) $(MODULES)

nilaway-ratchet-test:
	@./tools/check-nilaway-ratchet-test

api-compatibility: $(TOOLS_STAMP)
	@./tools/check-api-compatibility $(APIDIFF) $(API_COMPATIBILITY_BASELINE) \
		$(API_COMPATIBILITY_EXCEPTIONS) yagomodel yagoproto yagocrawlcontract yagoegress

api-compatibility-test: $(TOOLS_STAMP)
	@./tools/check-api-compatibility-environment-test $(APIDIFF)

govulncheck: $(TOOLS_STAMP)
	@set -e; for m in $(MODULES); do \
		echo "==> govulncheck $$m"; \
		( cd $$m && $(GOVULNCHECK) -scan=symbol ./... ); \
	done

vet:
	@set -e; for m in $(MODULES); do \
		echo "==> vet $$m"; \
		( cd $$m && $(GO) vet ./... ); \
	done

arch: $(TOOLS_STAMP)
	@set -e; for m in $(MODULES); do \
		echo "==> arch $$m"; \
		( cd $$m && $(GO_ARCH_LINT) check ); \
	done

race:
	@set -e; for m in $(MODULES); do \
		echo "==> race $$m"; \
		( cd $$m && $(GO) test -p=1 -parallel=8 -race ./... ); \
	done

test: race

test-shuffle:
	@case "$(TEST_SHUFFLE_SEED)" in \
		''|*[!0-9]*) echo "invalid test shuffle seed" >&2; exit 1 ;; \
	esac
	@if [ "$(TEST_SHUFFLE_SEED)" -lt 1 ]; then \
		echo "test shuffle seed must be positive" >&2; exit 1; \
	fi
	@set -e; for m in $(MODULES); do \
		echo "==> test-shuffle $$m seed $(TEST_SHUFFLE_SEED)"; \
		( cd $$m && $(GO) test -count=1 -shuffle=$(TEST_SHUFFLE_SEED) ./... ); \
	done

fuzz-smoke:
	@./tools/run-fuzz-smoke $(GO) $(FUZZ_SMOKE_TIME) $(MODULES)

cover:
	@set -e; for m in $(MODULES); do \
		echo "==> cover $$m"; \
		( cd $$m && $(GO) test -coverprofile=$(COVER_PROFILE) ./... && \
			grep -vE '$(COVER_EXCLUDE)' $(COVER_PROFILE) > $(COVER_PROFILE).gated; \
			$(GO) tool cover -func=$(COVER_PROFILE).gated ); \
	done

coverage-check-test:
	@./tools/require-exact-coverage-test

go-module-download-test:
	@sh deploy/test-go-module-download.sh

cover-check:
	@set -e; for m in $(MODULES); do \
		echo "==> cover-check $$m (min $(COVERAGE_MIN)%)"; \
		( cd $$m && \
			if ! $(GO) test -p=1 -parallel=8 -race -coverprofile=$(COVER_PROFILE) ./... > $(COVER_PROFILE).log 2>&1; then \
				cat $(COVER_PROFILE).log; \
				echo "cover-check: test run failed in $$m"; \
				exit 1; \
			fi; \
			grep -vE '$(COVER_EXCLUDE)' $(COVER_PROFILE) > $(COVER_PROFILE).gated; \
			$(COVERAGE_CHECK) $(COVER_PROFILE).gated $(COVERAGE_MIN) || \
				{ echo "coverage below $(COVERAGE_MIN)% in $$m"; exit 1; } ); \
	done

build:
	@set -e; for m in $(MODULES); do \
		echo "==> build $$m"; \
		( cd $$m && $(GO) build ./... ); \
	done

compose-images:
	VERSION=$(PRODUCT_VERSION) SOURCE_REVISION=$(SOURCE_REVISION) \
		$(E2E_CONTAINER_CLI) compose -f docker-compose.yml.example build

proto-tools:
	GOBIN=$(TOOLS_BIN) $(GO) install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	GOBIN=$(TOOLS_BIN) $(GO) install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)

proto:
	cd yagocrawlcontract && PATH="$(TOOLS_BIN):$$PATH" $(PROTOC) \
		--go_out=. --go_opt=module=$(PROTO_MODULE) \
		--go-grpc_out=. --go-grpc_opt=module=$(PROTO_MODULE) \
		-I proto proto/crawlexchange.proto

peer-hash:
	cd yagonode && $(GO) run ./cmd/yago-peer-hash

verify: tidy-check fmt-check vet lint gosec nilaway nilaway-ratchet-test api-compatibility api-compatibility-test govulncheck arch coverage-check-test go-module-download-test race test-shuffle fuzz-smoke cover-check build

e2e-node-image:
	DOCKER_BUILDKIT=1 $(E2E_CONTAINER_CLI) build \
		--build-arg SOURCE_REVISION=$(SOURCE_REVISION) \
		--build-arg VERSION=$(PRODUCT_VERSION) \
		-f yagonode/Dockerfile -t $(E2E_NODE_IMAGE) .

e2e-crawler-image:
	DOCKER_BUILDKIT=1 $(E2E_CONTAINER_CLI) build \
		--build-arg SOURCE_REVISION=$(SOURCE_REVISION) \
		--build-arg VERSION=$(PRODUCT_VERSION) \
		-f yago-crawler/Dockerfile -t $(E2E_CRAWLER_IMAGE) .

e2e-node: e2e-node-image
	cd yagonode/test/e2e && GOWORK=off $(E2E_DOCKER_ENV) YAGO_NODE_IMAGE=$(E2E_NODE_IMAGE) \
		$(GO) test -tags e2e -timeout $(E2E_TIMEOUT) -count=1 -v ./...

e2e-crawler: e2e-node-image e2e-crawler-image
	cd yago-crawler/test/e2e && GOWORK=off $(E2E_DOCKER_ENV) \
		YAGO_CRAWLER_IMAGE=$(E2E_CRAWLER_IMAGE) YAGO_NODE_IMAGE=$(E2E_NODE_IMAGE) \
		$(GO) test -tags e2e -timeout $(E2E_TIMEOUT) -count=1 -v ./...

e2e: e2e-node e2e-crawler
