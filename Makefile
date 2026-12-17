# openemail CLI — developer targets.
BINARY      := openemail
PKG         := github.com/Open-Email/cli
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS     := -s -w -X $(PKG)/internal/cli.Version=$(VERSION)

# Local dev core (wrangler dev) + seed keys, for the integration target.
OPENEMAIL_API_URL ?= http://localhost:8787
export OPENEMAIL_API_URL

# Sibling core checkout, source of the vendored OpenAPI snapshot. The repo is
# `Open-Email/core` and checks out as `core`; this said `../openemail-core`, a
# name nothing uses, so every target below failed on the one layout there is —
# the snapshot was never refreshed rather than refreshed and wrong, which is a
# drift that announces itself as nothing at all. CORE_DIR overrides it (CI
# passes `.core`).
CORE_DIR ?= ../core

.PHONY: build install test vet fmt lint tidy clean snapshot next prepare publish release sync-spec sync-spec-check integration live completions reference help

build: ## Build the binary into ./bin
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/openemail

install: ## go install the binary
	go install -ldflags "$(LDFLAGS)" ./cmd/openemail

test: ## Run the fast unit tests
	go test -race ./...

vet: ## go vet
	go vet ./...

fmt: ## Check formatting (fails if any file is unformatted)
	@test -z "$$(gofmt -l .)" || (echo "unformatted:"; gofmt -l .; exit 1)

lint: fmt vet ## fmt + vet

tidy: ## go mod tidy
	go mod tidy

clean: ## Remove build artifacts
	rm -rf bin completions dist

snapshot: ## Dry-run a full goreleaser build (needs goreleaser installed)
	goreleaser release --snapshot --clean

next: ## The version the waiting notes ask for (Semantic Versioning, from their kinds)
	./scripts/release-state.sh next

# The version a release command was given (make prepare VERSION=v0.9.0): VERSION
# only when it comes from the command line or the environment, never the build's
# default above (git describe, v0.8.0-14-gfbd33b6), which no release takes.
RELEASE_VERSION = $(if $(filter command line environment environment override,$(origin VERSION)),$(VERSION))

prepare: ## Make the waiting notes the next version, before a release: make prepare [VERSION=v0.9.0] (worked out from the notes when not given)
	./scripts/release-state.sh prepare $(RELEASE_VERSION)

publish: ## Mark a release out once its tag is on origin: make publish VERSION=v0.9.0
	@test -n "$(RELEASE_VERSION)" || { echo "usage: make publish VERSION=vX.Y.Z"; exit 1; }
	./scripts/release-state.sh publish $(RELEASE_VERSION)

release: ## Cut the release waiting in releases.json: make release [VERSION=v0.9.0] [MESSAGE="..."]
	./scripts/release.sh $(RELEASE_VERSION) $(if $(MESSAGE),-m "$(MESSAGE)")

sync-spec: ## Refresh the vendored openapi.snapshot.json from core ($(CORE_DIR); run `npm run spec` there first)
	@test -f $(CORE_DIR)/openapi.snapshot.json || { echo "not found: $(CORE_DIR)/openapi.snapshot.json (set CORE_DIR or run 'npm run spec' in core)"; exit 1; }
	cp $(CORE_DIR)/openapi.snapshot.json ./openapi.snapshot.json
	@echo "vendored openapi.snapshot.json from $(CORE_DIR)"
# CORE_REF records WHICH core commit the snapshot came from, stamped rather than
# hand-maintained so it cannot quietly name a different core than the file
# beside it. CI checks core out AT this ref and runs sync-spec-check, so the
# pin is what makes that check mean something. A dirty core is stamped but
# warned about: the sha then names a commit whose tree is not what was copied.
	@sha=$$(git -C $(CORE_DIR) rev-parse HEAD 2>/dev/null) && [ -n "$$sha" ] && { \
		echo "$$sha" > CORE_REF; echo "stamped CORE_REF $$sha"; \
		[ -z "$$(git -C $(CORE_DIR) status --porcelain)" ] || \
			echo "WARNING: $(CORE_DIR) has uncommitted changes — CORE_REF names a commit whose tree is NOT what was just copied."; \
	} || echo "could not read a git HEAD from $(CORE_DIR); CORE_REF left as is"

sync-spec-check: ## Verify the vendored snapshot still matches core's ($(CORE_DIR)); exit 1 if stale
	@test -f $(CORE_DIR)/openapi.snapshot.json || { echo "not found: $(CORE_DIR)/openapi.snapshot.json (set CORE_DIR or run 'npm run spec' in core)"; exit 1; }
	@cmp -s $(CORE_DIR)/openapi.snapshot.json ./openapi.snapshot.json || { \
		echo "vendored openapi.snapshot.json is out of date with $(CORE_DIR). Run 'make sync-spec'."; exit 1; }
	@echo "vendored openapi.snapshot.json is up to date (pinned core ref: $$(cat CORE_REF 2>/dev/null || echo none))"

reference: ## Write docs/reference.json, the command tree the website's CLI pages are written from
	go test ./internal/cli -run TestReferenceIsCurrent -count=1 -update-reference
	@echo "wrote docs/reference.json"

completions: build ## Generate shell completions into ./completions
	@mkdir -p completions
	@for sh in bash zsh fish; do ./bin/$(BINARY) completion $$sh > completions/$(BINARY).$$sh; done
	@echo "wrote completions/$(BINARY).{bash,zsh,fish}"

integration: build ## Run the integration suite against local wrangler dev (must be running + seeded)
	go test -tags integration -race ./test/...

live: ## Run the live e2e suite against a DEPLOYED core (needs OE_HOST + OE_SYSTEM_KEY; see test/live/README.md)
	go test -tags live -count=1 -timeout 20m ./test/live/...

help: ## List targets
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS=":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'
