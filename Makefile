# All Go compilation runs in casjaysdev/go:latest containers.

PROJECT_NAME := $(shell sed -n 's/^project_name:[[:space:]]*//p' IDEA.md 2>/dev/null | head -n1 | tr -d '[:space:]')
ifeq ($(strip $(PROJECT_NAME)),)
PROJECT_NAME := $(shell git remote get-url origin 2>/dev/null | sed -E 's|.*/([^/]+)(\.git)?$$|\1|' || basename "$$(pwd)")
endif
PROJECT_ORG := $(shell sed -n 's/^project_org:[[:space:]]*//p' IDEA.md 2>/dev/null | head -n1 | tr -d '[:space:]')
ifeq ($(strip $(PROJECT_ORG)),)
PROJECT_ORG := $(shell git remote get-url origin 2>/dev/null | sed -E 's|.*/([^/]+)/[^/]+(\.git)?$$|\1|' || basename "$$(dirname "$$(pwd)")")
endif
INTERNAL_NAME := $(shell sed -nE 's/^internal_name:[[:space:]]*//p' IDEA.md | head -n1 | tr -d '[:space:]')
ifeq ($(strip $(INTERNAL_NAME)),)
INTERNAL_NAME := $(PROJECT_NAME)
endif
CLIENT_NAME := $(shell sed -n 's/^client_binary:[[:space:]]*//p' IDEA.md 2>/dev/null | head -n1 | tr -d '[:space:]')
ifeq ($(strip $(CLIENT_NAME)),)
CLIENT_NAME := $(PROJECT_NAME)-cli
endif
BINDIR ?= binaries
RELDIR ?= releases
ifneq ($(filter /%,$(BINDIR)),)
DOCKER_BINDIR := /buildout
BINDIR_MOUNT := -v $(BINDIR):$(DOCKER_BINDIR)
else
DOCKER_BINDIR := $(BINDIR)
BINDIR_MOUNT :=
endif
ifneq ($(filter /%,$(RELDIR)),)
DOCKER_RELDIR := /releaseout
RELDIR_MOUNT := -v $(RELDIR):$(DOCKER_RELDIR)
else
DOCKER_RELDIR := $(RELDIR)
RELDIR_MOUNT :=
endif

VERSION ?= $(shell v=; [ -r release.txt ] && v=$$(tr -d '[:space:]' < release.txt); if [ -n "$$v" ]; then echo "$$v"; else git rev-parse --short=7 HEAD 2>/dev/null || echo devel; fi)
COMMIT_ID := $(shell git rev-parse --short=7 HEAD 2>/dev/null || echo N/A)
BUILD_EPOCH := $(shell date -u +%s)
BUILD_DATE := $(shell date -u -d @$(BUILD_EPOCH) +"%Y-%m-%dT%H:%M:%SZ")
OFFICIAL_SITE := $(shell [ -f site.txt ] && cat site.txt || printf '%s' "$${OFFICIAL_SITE:-}")
REGISTRY ?= ghcr.io/$(PROJECT_ORG)/$(PROJECT_NAME)

LDFLAGS := -s -w \
	-X 'main.Version=$(VERSION)' \
	-X 'main.CommitID=$(COMMIT_ID)' \
	-X 'main.BuildEpoch=$(BUILD_EPOCH)' \
	-X 'main.OfficialSite=$(OFFICIAL_SITE)'
CLI_LDFLAGS := -s -w \
	-X 'main.Version=$(VERSION)' \
	-X 'main.CommitID=$(COMMIT_ID)' \
	-X 'main.BuildEpoch=$(BUILD_EPOCH)' \
	-X 'main.OfficialSite=$(OFFICIAL_SITE)'
DEBUG_LDFLAGS := \
	-X 'main.Version=$(VERSION)' \
	-X 'main.CommitID=$(COMMIT_ID)' \
	-X 'main.BuildEpoch=$(BUILD_EPOCH)' \
	-X 'main.OfficialSite=$(OFFICIAL_SITE)'
CLI_DEBUG_LDFLAGS := \
	-X 'main.Version=$(VERSION)' \
	-X 'main.CommitID=$(COMMIT_ID)' \
	-X 'main.BuildEpoch=$(BUILD_EPOCH)' \
	-X 'main.OfficialSite=$(OFFICIAL_SITE)'
DEBUG_GCFLAGS := all=-N -l
PLATFORMS ?= linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64,windows/arm64,freebsd/amd64,freebsd/arm64

GO_CACHE ?= $(if $(GOMODCACHE),$(GOMODCACHE),$(HOME)/go/pkg/mod)
GO_BUILD ?= $(if $(GOCACHE),$(GOCACHE),$(HOME)/.cache/go-build/$(PROJECT_NAME))
GO_IMAGE := casjaysdev/go:latest
DOCKER_MEM ?= 4g
DOCKER_CPUS ?= 2
DOCKER_CPU_SHARES ?= 256
DOCKER_TIMEOUT ?= 3600
DOCKER_RUN := timeout -k 30 $(DOCKER_TIMEOUT) docker run --rm --no-healthcheck \
	--name $(PROJECT_NAME)-$$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n') \
	--memory=$(DOCKER_MEM) --cpus=$(DOCKER_CPUS) --cpu-shares=$(DOCKER_CPU_SHARES)
GO_DOCKER_RUN := $(DOCKER_RUN) \
	-v $(PWD):/app -w /app \
	-v $(GO_CACHE):/usr/local/share/go/pkg/mod \
	-v $(GO_BUILD):/usr/local/share/go/cache \
	-e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
	-e XDG_CACHE_HOME=/usr/local/share/go/cache/xdg
GO_DOCKER := $(GO_DOCKER_RUN) $(GO_IMAGE)
GO_TEST_DOCKER := $(DOCKER_RUN) --tmpfs /tmp:rw,exec,size=2g,mode=1777 \
	-v $(PWD):/app -w /app \
	-v $(GO_CACHE):/usr/local/share/go/pkg/mod \
	-v $(GO_BUILD):/usr/local/share/go/cache \
	-e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
	-e XDG_CACHE_HOME=/usr/local/share/go/cache/xdg $(GO_IMAGE)

.DEFAULT_GOAL := help
.PHONY: build test release docker clean help

build: clean
	@mkdir -p $(BINDIR) $(GO_CACHE) $(GO_BUILD)
	@echo "Building debug binaries, version $(VERSION)..."
	@$(GO_DOCKER_RUN) $(BINDIR_MOUNT) -e BUILD_LDFLAGS="$(DEBUG_LDFLAGS)" -e CLI_LDFLAGS="$(CLI_DEBUG_LDFLAGS)" -e BUILD_GCFLAGS="$(DEBUG_GCFLAGS)" $(GO_IMAGE) sh -c '\
		set -e; \
		go mod tidy; \
		go mod download; \
		GOOS=$$(go env GOOS) GOARCH=$$(go env GOARCH) go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$BUILD_LDFLAGS" -o $(DOCKER_BINDIR)/$(PROJECT_NAME) ./src; \
		if [ -d src/client ]; then GOOS=$$(go env GOOS) GOARCH=$$(go env GOARCH) go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$CLI_LDFLAGS" -o $(DOCKER_BINDIR)/$(CLIENT_NAME) ./src/client; fi; \
		for platform in $$(echo "$(PLATFORMS)" | tr "," " "); do \
			os=$${platform%/*}; arch=$${platform#*/}; ext=""; \
			[ "$$os" = windows ] && ext=.exe; \
			GOOS=$$os GOARCH=$$arch go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$BUILD_LDFLAGS" -o $(DOCKER_BINDIR)/$(PROJECT_NAME)-$$os-$$arch$$ext ./src; \
			if [ -d src/client ]; then GOOS=$$os GOARCH=$$arch go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$CLI_LDFLAGS" -o $(DOCKER_BINDIR)/$(CLIENT_NAME)-$$os-$$arch$$ext ./src/client; fi; \
		done; \
		if [ -d src/client/gui ]; then \
			for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do \
				os=$${platform%/*}; arch=$${platform#*/}; ext=""; [ "$$os" = windows ] && ext=.exe; \
				GOOS=$$os GOARCH=$$arch go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -tags gui -ldflags "$$CLI_LDFLAGS" -o $(DOCKER_BINDIR)/$(CLIENT_NAME)-gui-$$os-$$arch$$ext ./src/client; \
			done; \
		fi'
	@echo "Build complete: $(BINDIR)/"

test:
	@mkdir -p $(GO_CACHE) $(GO_BUILD)
	@echo "Running Docker quality gates and unit tests..."
	@$(GO_TEST_DOCKER) sh -c '\
		set -eu; \
		temp_parent="$${TMPDIR:-/tmp}/$(PROJECT_ORG)"; mkdir -p "$$temp_parent"; \
		covdir=$$(mktemp -d "$$temp_parent/$(INTERNAL_NAME)-XXXXXX"); trap "rm -rf $$covdir" EXIT; export TMPDIR="$$covdir"; \
		go mod download; go vet -p 1 ./...; staticcheck ./...; govulncheck ./...; \
		if ls tests/*.sh >/dev/null 2>&1; then shellcheck tests/*.sh; shfmt -d -i 2 -ci tests/*.sh; fi; \
		GOOS=linux GOARCH=amd64 go run ./src/swagger/cmd/openapi-gen; \
		mkdir -p "$$covdir/data"; go test -p 1 -timeout 5m -cover ./... -args -test.gocoverdir="$$covdir/data"; \
		go tool covdata textfmt -i="$$covdir/data" -o="$$covdir/coverage.out"; \
		total=$$(go tool cover -func="$$covdir/coverage.out" | awk "/^total:/ {gsub(/%/, \"\", \$$3); print \$$3}"); \
		echo "Total coverage: $${total}%"; \
		if ! awk "BEGIN { exit !($${total} >= 60) }"; then echo "Coverage $${total}% is below the 60% floor" >&2; exit 1; fi'
	@echo "Quality gates and unit tests passed"
	@./tests/run_tests.sh

release:
	@mkdir -p $(RELDIR) $(GO_CACHE) $(GO_BUILD)
	@find $(RELDIR) -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
	@echo "Building production binaries, version $(VERSION)..."
	@$(GO_DOCKER_RUN) $(RELDIR_MOUNT) -e BUILD_LDFLAGS="$(LDFLAGS)" -e CLI_LDFLAGS="$(CLI_LDFLAGS)" $(GO_IMAGE) sh -c '\
		set -e; go mod tidy; go mod download; \
		for platform in $$(echo "$(PLATFORMS)" | tr "," " "); do \
			os=$${platform%/*}; arch=$${platform#*/}; ext=""; [ "$$os" = windows ] && ext=.exe; \
			GOOS=$$os GOARCH=$$arch go build -buildvcs=false -trimpath -ldflags "$$BUILD_LDFLAGS" -o $(DOCKER_RELDIR)/$(PROJECT_NAME)-$$os-$$arch$$ext ./src; \
			if [ -d src/client ]; then GOOS=$$os GOARCH=$$arch go build -buildvcs=false -trimpath -ldflags "$$CLI_LDFLAGS" -o $(DOCKER_RELDIR)/$(CLIENT_NAME)-$$os-$$arch$$ext ./src/client; fi; \
		done; \
		if [ -d src/client/gui ]; then \
			for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do \
				os=$${platform%/*}; arch=$${platform#*/}; ext=""; [ "$$os" = windows ] && ext=.exe; \
				GOOS=$$os GOARCH=$$arch go build -buildvcs=false -trimpath -tags gui -ldflags "$$CLI_LDFLAGS" -o $(DOCKER_RELDIR)/$(CLIENT_NAME)-gui-$$os-$$arch$$ext ./src/client; \
			done; \
		fi'
	@echo "$(VERSION)" > $(RELDIR)/version.txt
	@tar --exclude='.git' --exclude='.github' --exclude='.gitea' --exclude='.forgejo' --exclude='.gitlab' --exclude='binaries' --exclude='releases' --exclude='*.tar.gz' -czf $(RELDIR)/$(PROJECT_NAME)-$(VERSION)-source.tar.gz .
	@cd $(RELDIR) && set -eu; FILES="$$(find . -maxdepth 1 -type f ! -name sha256.txt ! -name sha512.txt -print | LC_ALL=C sort | sed 's#^./##')"; printf '%s\n' "$$FILES" | while IFS= read -r file; do [ -z "$$file" ] || sha256sum "$$file"; done > sha256.txt; printf '%s\n' "$$FILES" | while IFS= read -r file; do [ -z "$$file" ] || sha512sum "$$file"; done > sha512.txt
	@echo "Release build complete: $(RELDIR)/"

docker:
	@echo "Building host-platform image and loading it locally..."
	@docker buildx create --name multiarch-builder --use >/dev/null 2>&1 || docker buildx use multiarch-builder
	@docker buildx build --build-arg VERSION="$(VERSION)" --build-arg COMMIT_ID="$(COMMIT_ID)" --build-arg BUILD_DATE="$(BUILD_DATE)" --build-arg BUILD_EPOCH="$(BUILD_EPOCH)" --build-arg OFFICIAL_SITE="$(OFFICIAL_SITE)" -f docker/Dockerfile -t $(REGISTRY):latest -t $(REGISTRY):$(VERSION) --load .
	@DOCKER_TEST_IMAGE=$(REGISTRY):latest bash tests/image.sh

clean:
	@echo "Cleaning build artifacts..."
	@rm -rf -- $(BINDIR)/ $(RELDIR)/
	@echo "Clean complete"

help:
	@echo "Targets:"
	@echo "  build    Debug binaries for all platforms to $(BINDIR)/"
	@echo "  test     Lints, vulnerability scan, unit tests, and basic binary checks"
	@echo "  release  Production binaries, source archive, and checksums to $(RELDIR)/"
	@echo "  docker   Build and test the host-platform container image locally"
	@echo "  clean    Remove $(BINDIR)/ and $(RELDIR)/"
	@echo "  help     Show this target list"
