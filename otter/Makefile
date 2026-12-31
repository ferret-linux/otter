GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)
GO_BUILD_ENV := CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH)

COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION ?= 0.1.0
LDFLAGS := -X github.com/reynard-linux/otter/internal/cli.commit=$(COMMIT) -X github.com/reynard-linux/otter/internal/cli.buildTime=$(BUILD_TIME) -X github.com/reynard-linux/otter/internal/cli.version=$(VERSION)

.PHONY: version
version: export RELEASE_VERSION := $(VERSION)
version:
	@RELEASE_VERSION="$$RELEASE_VERSION" awk 'BEGIN { v = ENVIRON["RELEASE_VERSION"]; exit !(v ~ /^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$$/) }' || { echo "usage: make version VERSION=X.Y.Z" >&2; exit 1; }
	@set -e; for f in internal/insidecontainer/assets/*; do \
		[ -f "$$f" ] || continue; \
		tmp=$$(mktemp); \
		if awk -v version="$$RELEASE_VERSION" \
			'/^VERSION[[:space:]]*=[[:space:]]*"/ { sub(/"[^"]*"$$/, "\"" version "\"") } \
			 /^version="/ { sub(/"[^"]*"$$/, "\"" version "\"") } \
			 { print }' "$$f" > "$$tmp"; then \
			cp "$$tmp" "$$f"; \
		else \
			rm -f "$$tmp"; exit 1; \
		fi; \
		rm -f "$$tmp"; \
	done
	@echo "Otter version, commit and build time are injected at build time; Go version is reported at runtime. Build with: make build VERSION=$$RELEASE_VERSION"

.PHONY: build
build:
	$(GO_BUILD_ENV) go build -ldflags "$(LDFLAGS)" -o ./bin/otter ./cmd/otter

.PHONY: completions
completions: build
	./bin/otter completion bash > completions/otter.bash
	python3 scripts/harden-bash-completion.py completions/otter.bash
	./bin/otter completion fish > completions/otter.fish
	./bin/otter completion zsh > completions/otter.zsh

.PHONY: test
test: vet
	$(GO_BUILD_ENV) go test -v ./...

.PHONY: vet
vet:
	$(GO_BUILD_ENV) go vet ./...

.PHONY: fmt
fmt:
	$(GO_BUILD_ENV) go fmt ./...

PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin
BASHCOMPLETION_DIR ?= $(PREFIX)/share/bash-completion/completions
FISHCOMPLETION_DIR ?= $(HOME)/.config/fish/completions
ZSHCOMPLETION_DIR ?= $(PREFIX)/share/zsh/site-functions

.PHONY: install
install: build
	install -d "$(DESTDIR)$(BINDIR)"
	install -m 0755 ./bin/otter "$(DESTDIR)$(BINDIR)/otter"
	install -d "$(DESTDIR)$(BASHCOMPLETION_DIR)"
	install -m 0644 ./completions/otter.bash "$(DESTDIR)$(BASHCOMPLETION_DIR)/otter"
	install -d "$(DESTDIR)$(FISHCOMPLETION_DIR)"
	install -m 0644 ./completions/otter.fish "$(DESTDIR)$(FISHCOMPLETION_DIR)/otter.fish"
	install -d "$(DESTDIR)$(ZSHCOMPLETION_DIR)"
	install -m 0644 ./completions/otter.zsh "$(DESTDIR)$(ZSHCOMPLETION_DIR)/_otter"

.PHONY: uninstall
uninstall:
	rm -f "$(DESTDIR)$(BINDIR)/otter"
	rm -f "$(DESTDIR)$(BASHCOMPLETION_DIR)/otter"
	rm -f "$(DESTDIR)$(FISHCOMPLETION_DIR)/otter.fish"
	rm -f "$(DESTDIR)$(ZSHCOMPLETION_DIR)/_otter"

.PHONY: clean
clean:
	rm -f ./bin/otter

.PHONY: lint
lint:
	$(GO_BUILD_ENV) golangci-lint run --verbose

.PHONY: lint-fix
lint-fix:
	$(GO_BUILD_ENV) golangci-lint run --fix

.PHONY: newline-fix
newline-fix:
	@files=$$(git ls-files '*.sh' '*.go' '*.help' '*.conf' '*.fish'; git ls-files | grep -E '(^|/)(sudoers|pam-su)$$'); \
	files=$$(printf '%s\n' "$$files" | sort -u); \
	for f in $$files; do \
		[ -s "$$f" ] || continue; \
		perl -i -0pe 's/\n*\z/\n/' "$$f"; \
	done

# Aggregate check targets. Both are phony: tests/ is a directory, so a
# non-phony target would be reported as up to date and never run anything.
.PHONY: tests tests-local
tests: test tests-local

tests-local:
	bash tests/golang/check.sh
	python3 tests/python/check.py
	bash tests/shellcheck/check.sh
	bash tests/scripts/check.sh
	bash tests/e2e/cli/check.sh
	bash tests/e2e/backup/check.sh
	bash tests/e2e/images/check.sh
	bash tests/holt/check.sh
