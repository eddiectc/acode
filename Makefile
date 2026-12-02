GO ?= go
GOIMPORTS ?= goimports
GOLANGCI_LINT ?= golangci-lint
GOVULNCHECK ?= govulncheck
BIN := bin/acode
DIST := dist
INSTALL_DIR ?= $(HOME)/.local/bin
PKGS := ./...
# What `make review-size` measures against; the merge base, not the tip, so
# commits that landed on the base after the branch forked do not count.
BASE ?= main
# The image runs linux whatever the host is, so this is not GOOS.
IMAGE_GOOS := linux
IMAGE_GOARCH := $(shell $(GO) env GOARCH)

.PHONY: all build install test vet clean docs-check review-size fmt-check lint vuln dod dist image

all: build test

build:
	mkdir -p bin
	$(GO) build -trimpath -o $(BIN) ./cmd/acode

# The tree the image copies from: dist/linux/<arch>/acode. The Release workflow
# builds the same path for each platform it publishes.
dist:
	mkdir -p $(DIST)/$(IMAGE_GOOS)/$(IMAGE_GOARCH)
	CGO_ENABLED=0 GOOS=$(IMAGE_GOOS) GOARCH=$(IMAGE_GOARCH) \
	  $(GO) build -trimpath -o $(DIST)/$(IMAGE_GOOS)/$(IMAGE_GOARCH)/acode ./cmd/acode

# Needs a working container runtime and BuildKit. VERSION labels the image; the
# binary reports what `make dist` built, so the two can differ in a local build.
image: dist
	docker build \
	  --build-arg VERSION="$$(git describe --tags --always)" \
	  --build-arg REVISION="$$(git rev-parse HEAD)" \
	  -t acode:local .

install: build
	mkdir -p $(INSTALL_DIR)
	install -m 0755 $(BIN) $(INSTALL_DIR)/acode

test:
	$(GO) test -race -count=1 $(PKGS)

vet:
	$(GO) vet $(PKGS)

fmt-check:
	@if command -v $(GOIMPORTS) >/dev/null 2>&1; then \
	  out="$$($(GOIMPORTS) -l .)"; \
	else \
	  echo "note: $(GOIMPORTS) not found; using gofmt -l ." >&2; \
	  out="$$(gofmt -l .)"; \
	fi; \
	if [ -n "$$out" ]; then \
	  echo "unformatted files:" >&2; echo "$$out" >&2; exit 1; \
	fi

lint:
	@command -v $(GOLANGCI_LINT) >/dev/null 2>&1 || { \
	  echo "missing $(GOLANGCI_LINT); install it or set GOLANGCI_LINT" >&2; exit 1; \
	}
	$(GOLANGCI_LINT) run

vuln:
	@command -v $(GOVULNCHECK) >/dev/null 2>&1 || { \
	  echo "missing $(GOVULNCHECK); install it or set GOVULNCHECK" >&2; exit 1; \
	}
	$(GOVULNCHECK) $(PKGS)

dod: docs-check fmt-check vet lint test build vuln
	@echo "Automated definition-of-done checks passed."
	@echo "Manual checks still apply: requested behavior, clean cutover, edge"
	@echo "cases, real-provider smokes, and the actual UI/CLI surface."
	@echo "See docs/definition-of-done.md."

# docs-check fails on a broken relative link, on a number in a limits.md cap
# row's value cell that has drifted from its constant (or has none and no stated
# reason), and on a SettingSecret the masked row does not name. The number checks
# live in the packages that own the constants, so they compare the page to the
# value itself rather than to a copy.
docs-check:
	$(GO) test $(PKGS) -run '^TestDocumented' -count=1
	@status=0; \
	for f in README.md AGENTS.md $$(find docs -type f -name '*.md' | sort); do \
	  dir=$$(dirname "$$f"); \
	  awk '/^[[:space:]]*(```|~~~)/{fence=!fence; next} !fence' "$$f" | \
	  sed -E 's/`[^`]*`//g' | \
	  grep -oE '!?\[[^]]*\]\([^)]+\)' | \
	  sed -E 's/^!?\[[^]]*\]\(//; s/\)$$//' | \
	  while IFS= read -r link; do \
	    case "$$link" in http://*|https://*|mailto:*|'#'*) continue;; esac; \
	    target=$${link%%#*}; target=$${target%% *}; \
	    [ -z "$$target" ] && continue; \
	    if [ ! -e "$$dir/$$target" ]; then \
	      echo "$$f: broken link: $$link"; exit 1; \
	    fi; \
	  done || status=1; \
	done; \
	exit $$status

# The pull request's size section: changed files and lines between the merge
# base with BASE and HEAD, with pure renames counted apart because review.md
# does not count them. Paste the output; do not retype it.
review-size:
	@mb="$$(git merge-base $(BASE) HEAD)" || { \
	  echo "no merge base with $(BASE); fetch it or set BASE=<ref>" >&2; \
	  exit 1; \
	}; \
	files="$$(git diff --name-status -M "$$mb" HEAD | \
	  awk -F'\t' '$$1 == "R100" { rename++; next } { files++ } \
	    END { printf "%d file%s", files, files == 1 ? "" : "s"; \
	          if (rename) printf ", %d renamed", rename }')" ; \
	lines="$$(git diff --numstat -M "$$mb" HEAD | \
	  awk '$$1 == "-" { binary++; next } { add += $$1; del += $$2 } \
	    END { changed = add + del; \
	          printf "%d changed line%s (+%d/-%d)", changed, \
	            changed == 1 ? "" : "s", add, del; \
	          if (binary) printf ", %d binary file%s", binary, \
	            binary == 1 ? "" : "s" }')" ; \
	echo "$$files, $$lines from $$(git rev-parse --short "$$mb") (merge base with $(BASE))"

clean:
	rm -rf bin $(DIST)
