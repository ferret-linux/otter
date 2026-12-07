OTTER_DIR ?= ../otter
# Holt runs whichever `otter` comes first on PATH; run and dev put this
# repo's build first.
OTTER_BIN_DIR := $(abspath $(OTTER_DIR))/bin

# npm ci rewrites this file, so it marks the last successful install.
DEPS := node_modules/.package-lock.json

.PHONY: help
help:
	@echo "Targets:"
	@echo "  make deps      Install the locked npm dependencies (npm ci)"
	@echo "  make build     Type-check and build Holt into dist/ and dist-electron/"
	@echo "  make otter     Build the otter CLI in $(OTTER_DIR)"
	@echo "  make run       Build otter and Holt, then launch Holt"
	@echo "  make dev       Launch Holt with live reload (Vite + Electron)"
	@echo "  make clean     Remove dist/ and dist-electron/"
	@echo "  make distclean Also remove node_modules/"

$(DEPS): package.json package-lock.json
	npm ci

.PHONY: deps
deps: $(DEPS)

.PHONY: build
build: $(DEPS)
	npm run build

.PHONY: otter
otter:
	$(MAKE) -C $(OTTER_DIR) build

.PHONY: run
run: export PATH := $(OTTER_BIN_DIR):$(PATH)
run: otter build
	npx electron .

.PHONY: dev
dev: export PATH := $(OTTER_BIN_DIR):$(PATH)
dev: otter $(DEPS)
	npm run electron:dev

.PHONY: clean
clean:
	rm -rf dist dist-electron

.PHONY: distclean
distclean: clean
	rm -rf node_modules
