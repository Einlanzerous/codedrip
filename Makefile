SHELL := /bin/bash
GO ?= go
BIN := bin/codedrip

# Stamping is opt-in (PRINCIPLES §4): a local build reports version `dev` and
# sha `null`. Never derive these from git here: `git describe` yields `v0.1.0`
# or `0.1.0-3-gabc1234`, neither of which is the bare release version.
# To stamp deliberately:
#   make build VERSION=0.1.0 COMMIT=<40-hex sha>
# The binary falls back to `dev` for anything that is not bare MAJOR.MINOR.PATCH.
VERSION ?=
COMMIT ?=
LDFLAGS := -s -w \
	-X main.version=$(VERSION) \
	-X main.commit=$(COMMIT)

BUN ?= bun
WEB := web
EMBED_DIR := internal/webui/dist
# Go tooling is scoped to the Go tree, so it never walks web/node_modules.
GO_PKGS := ./cmd/... ./internal/...
GO_DIRS := cmd internal

.PHONY: all build go-build web-build web-install ensure-embed web-dev web-check run test vet fmt tidy lint verify clean help

all: build

build: web-build go-build ## Build the web app, then the static binary with it embedded

go-build: ensure-embed ## Build the binary from whatever is in the embed dir
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/codedrip

web-install:
	cd $(WEB) && $(BUN) install --frozen-lockfile

web-build: web-install ## Build the Vue app into internal/webui/dist
	cd $(WEB) && $(BUN) run build
	@touch $(EMBED_DIR)/.gitkeep   # Vite's emptyOutDir wipes it; keep it tracked

ensure-embed: ## Make sure the embed dir exists, so go:embed compiles before a web build
	@mkdir -p $(EMBED_DIR)
	@[ -e $(EMBED_DIR)/.gitkeep ] || touch $(EMBED_DIR)/.gitkeep

web-dev: ## Vite with HMR on :5173, proxying /api and /healthz to :4022 (run `make run` alongside)
	cd $(WEB) && $(BUN) install && $(BUN) run dev

web-check: web-install ## vue-tsc, eslint and vitest
	cd $(WEB) && $(BUN) run type-check
	cd $(WEB) && $(BUN) run lint
	cd $(WEB) && $(BUN) run test

run: build ## Run the server (ESTATE=path to an estate.yaml, optional for now)
	$(BIN) serve $(if $(ESTATE),--estate $(ESTATE),)

test: ensure-embed ## Go tests with the race detector
	$(GO) test -race $(GO_PKGS) -count=1

vet: ensure-embed ## go vet
	$(GO) vet $(GO_PKGS)

fmt: ## gofmt -w
	gofmt -w $(GO_DIRS)

tidy: ## go mod tidy
	$(GO) mod tidy

lint: ensure-embed ## golangci-lint (falls back to go vet only when it is not installed)
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run $(GO_PKGS); \
	else \
		echo "golangci-lint not installed; falling back to go vet"; \
		$(GO) vet $(GO_PKGS); \
	fi

verify: ## web-check, web-build, then gofmt + vet + lint + test -race: the full gate, same list CI runs
	$(MAKE) web-check
	$(MAKE) web-build
	@out=$$(gofmt -l $(GO_DIRS)); if [ -n "$$out" ]; then echo "unformatted:"; echo "$$out"; exit 1; fi
	$(MAKE) vet
	$(MAKE) lint
	$(MAKE) test

clean: ## Remove build artifacts
	rm -rf bin
	find $(EMBED_DIR) -mindepth 1 ! -name .gitkeep -delete

help: ## List targets
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'

UNIT_DIR := $(HOME)/.config/systemd/user

.PHONY: install
install: build ## Install the binary and the systemd user unit, then restart it
	install -D -m 0755 bin/codedrip $(HOME)/.local/bin/codedrip
	install -D -m 0644 host/codedrip.service $(UNIT_DIR)/codedrip.service
	systemctl --user daemon-reload
	systemctl --user enable codedrip.service
	systemctl --user restart codedrip.service
