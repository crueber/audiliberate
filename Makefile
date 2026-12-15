SHELL := /bin/bash
.DEFAULT_GOAL := help

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Linux)
DESKTOP_TAGS := purego,gtk3
else
DESKTOP_TAGS := purego
endif

.PHONY: help dev fmt fmt-check lint test test-slow bench build repo-check product-check check social-card site cli release publish

help: ## Show available targets
	@awk 'BEGIN {FS = ":.*##"; printf "Usage:\n  make \033[36m<target>\033[0m\n\nTargets:\n"} /^[a-zA-Z0-9_-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

dev: ## Start the Wails desktop app in development mode
	cd desktop && WAILS_EXP_USE_WAKE=1 wails3 dev

fmt: ## Format all Go source files
	gofmt -w $$(find . -name '*.go' -not -path './desktop/frontend/*' -not -path './.git/*')

fmt-check: ## Verify Go source formatting without modifying files
	@bad="$$(gofmt -l $$(find . -name '*.go' -not -path './desktop/frontend/*' -not -path './.git/*'))"; \
	if [ -n "$$bad" ]; then \
		echo "Unformatted Go files:"; \
		printf '%s\n' "$$bad"; \
		exit 1; \
	fi

lint: ## Run go vet on root and desktop modules
	go vet ./...
	(cd desktop && CGO_ENABLED=0 go vet -tags '$(DESKTOP_TAGS)' ./...)

test: ## Run unit tests for root and desktop modules
	go test -count=1 ./...
	(cd desktop && CGO_ENABLED=0 go test -tags '$(DESKTOP_TAGS)' -count=1 ./...)

test-slow: ## Run race-detector tests for root and desktop modules
	mkdir -p reports && go test -race -count=1 ./... && (cd desktop && go test -tags '$(DESKTOP_TAGS)' -race -count=1 ./...)

bench: ## Run Go benchmarks and save output to reports/bench.txt
	set -o pipefail; mkdir -p reports && go test -run='^$$' -bench=. -benchmem ./... | tee reports/bench.txt

build: ## Build all packages in the root module
	go build ./...

repo-check: ## Verify repository layout, workflows, docs, and secret hygiene
	@bash scripts/check-repo.sh

product-check: ## Verify product checklist, GitHub Pages site, and assets
	@bash scripts/check-product.sh

check: fmt-check lint test repo-check product-check ## Run formatting, lint, test, repo, and product checks

social-card: ## Render the social preview card SVG and PNG
	python3 scripts/render-social-card.py

site: ## Verify static documentation site and Pages assets
	@bash scripts/check-product.sh

cli: ## Run the headless CLI (pass flags with ARGS="...")
	go run ./cmd/audiliberate $(ARGS)

release: ## Build CLI and desktop release packages
	./scripts/packaging/build-cli.sh
	./scripts/packaging/build-desktop.sh

publish: ## Publish a release to GitHub (from the development repository)
	@if [ -x scripts/publish-to-github.sh ]; then \
		echo "Usage: ./scripts/publish-to-github.sh --repo <owner/name> --version <vX.Y.Z> [--apply]"; \
		./scripts/publish-to-github.sh --help; \
	else \
		echo "Publishing runs from the development repository."; \
	fi
