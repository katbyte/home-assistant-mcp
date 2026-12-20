# recipes use bash for pipefail support (ubuntu's default sh is dash)
SHELL := /bin/bash
# a bare make formats and builds; without this it runs the first rule, which builds a lint tool
.DEFAULT_GOAL := default

GIT_COMMIT=$(shell git describe --always --long --dirty)
# falls back to dev when there is no tag yet (the || must wrap git, not sed, or it never fires)
GIT_VERSION=$(shell (git describe --tags --dirty 2>/dev/null || echo dev) | sed 's/-\([0-9]*\)-g/+\1@g/')
TEST_TIMEOUT?=15m
empty:=
space:=$(empty) $(empty)

# dev tool binaries are built into .tools/bin (gitignored) from the versions pinned in
# .tools/go.mod - the single source of truth for make and CI; dependabot keeps them updated.
# overridable because binaries cannot execute from a noexec mount (e.g. an smb checkout):
# make TOOLS_BIN=~/.cache/home-assistant-mcp/bin lint
TOOLS_BIN?=.tools/bin
ACTIONLINT=$(TOOLS_BIN)/actionlint
GOFUMPT=$(TOOLS_BIN)/gofumpt
GOLANGCI_LINT=$(TOOLS_BIN)/golangci-lint

# non-Go tools also live in .tools/bin at pinned versions, but the pins are here (dependabot
# cannot bump them): shellcheck, typos and zizmor are static binaries downloaded from their github
# releases, yamllint is pip installed into a repo-local venv and markdownlint-cli2 is npm installed
# into a repo-local prefix. all rebuild when this makefile changes.
MARKDOWNLINT_CLI2_VERSION=0.24.2
SHELLCHECK_VERSION=v0.12.0
TYPOS_VERSION=v1.53.0
YAMLLINT_VERSION=1.38.0
ZIZMOR_VERSION=v1.33.1
MARKDOWNLINT=$(TOOLS_BIN)/markdownlint-cli2
SHELLCHECK=$(TOOLS_BIN)/shellcheck
TYPOS=$(TOOLS_BIN)/typos
YAMLLINT=$(TOOLS_BIN)/yamllint
ZIZMOR=$(TOOLS_BIN)/zizmor

# golangci-lint with the azproviderlint module plugin compiled in (.tools/.custom-gcl.yml);
# lint runs use this binary, the plain go.mod one exists to bootstrap `golangci-lint custom`
GOLANGCI_LINT_MODULES=$(TOOLS_BIN)/golangci-with-modules

# one rule builds any Go tool: the import path comes from the tool directives in .tools/go.mod
# (via go list tool), so the makefile never repeats it - add a tool there and a variable above
$(TOOLS_BIN)/%: .tools/go.mod .tools/go.sum
	@echo "==> building $* (version pinned in .tools/go.mod)..."
	@mkdir -p $(TOOLS_BIN)
	@cd .tools && go build -o $(abspath $@) $$(go list tool | grep "/$*$$")

# explicit rules take precedence over the pattern rule above for the non-Go tools.
# `golangci-lint custom` always writes to .tools/bin (destination in .custom-gcl.yml), so move
# the result when TOOLS_BIN points elsewhere (e.g. a local dir because the checkout is noexec)
$(GOLANGCI_LINT_MODULES): .tools/.custom-gcl.yml $(GOLANGCI_LINT)
	@echo "==> building golangci-lint with plugins (versions pinned in .tools/.custom-gcl.yml)..."
	@cd .tools && mkdir -p bin && $(abspath $(GOLANGCI_LINT)) custom
	@if [ "$(abspath $(TOOLS_BIN))" != "$(abspath .tools/bin)" ]; then mv .tools/bin/golangci-with-modules $@; fi

$(SHELLCHECK): makefile
	@echo "==> downloading shellcheck $(SHELLCHECK_VERSION)..."
	@mkdir -p $(TOOLS_BIN)
	@os=$$(uname | tr 'A-Z' 'a-z'); arch=$$(uname -m); [ "$$arch" = "arm64" ] && arch=aarch64; \
		curl -sSfL "https://github.com/koalaman/shellcheck/releases/download/$(SHELLCHECK_VERSION)/shellcheck-$(SHELLCHECK_VERSION).$$os.$$arch.tar.xz" \
		| tar -xJ -O shellcheck-$(SHELLCHECK_VERSION)/shellcheck > $@ && chmod +x $@

$(YAMLLINT): makefile
	@command -v python3 >/dev/null || (echo "python3 is required to install yamllint (macOS: xcode CLT; Debian/Ubuntu: apt install python3-venv)" && exit 1)
	@echo "==> installing yamllint $(YAMLLINT_VERSION) into $(TOOLS_BIN)/../venv..."
	@mkdir -p $(TOOLS_BIN)
	@python3 -m venv $(TOOLS_BIN)/../venv && $(TOOLS_BIN)/../venv/bin/pip install -q yamllint==$(YAMLLINT_VERSION) && ln -sf ../venv/bin/yamllint $@

$(ZIZMOR): makefile
	@echo "==> downloading zizmor $(ZIZMOR_VERSION)..."
	@mkdir -p $(TOOLS_BIN)
	@case "$$(uname)" in Darwin) target=apple-darwin;; *) target=unknown-linux-gnu;; esac; \
		arch=$$(uname -m); [ "$$arch" = "arm64" ] && arch=aarch64; \
		curl -sSfL "https://github.com/zizmorcore/zizmor/releases/download/$(ZIZMOR_VERSION)/zizmor-$$arch-$$target.tar.gz" \
		| tar -xz -O zizmor > $@ && chmod +x $@

$(TYPOS): makefile
	@echo "==> downloading typos $(TYPOS_VERSION)..."
	@mkdir -p $(TOOLS_BIN)
	@case "$$(uname)" in Darwin) target=apple-darwin;; *) target=unknown-linux-musl;; esac; \
		arch=$$(uname -m); [ "$$arch" = "arm64" ] && arch=aarch64; \
		curl -sSfL "https://github.com/crate-ci/typos/releases/download/$(TYPOS_VERSION)/typos-$(TYPOS_VERSION)-$$arch-$$target.tar.gz" \
		| tar -xz -O ./typos > $@ && chmod +x $@

$(MARKDOWNLINT): makefile
	@command -v npm >/dev/null || (echo "npm is required to install markdownlint-cli2 (macOS: brew install node; Debian/Ubuntu: apt install npm)" && exit 1)
	@echo "==> installing markdownlint-cli2 $(MARKDOWNLINT_CLI2_VERSION) into $(TOOLS_BIN)/../npm..."
	@mkdir -p $(TOOLS_BIN)
	@npm install --silent --no-audit --no-fund --prefix $(TOOLS_BIN)/../npm markdownlint-cli2@$(MARKDOWNLINT_CLI2_VERSION) && ln -sf ../npm/node_modules/.bin/markdownlint-cli2 $@

default: fmt build

all: fmt build

help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "Usage: make \033[36m<target>\033[0m\n"} /^[a-zA-Z0-9_-]+:.*?##/ { printf "  \033[36m%-24s\033[0m%s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

##@ Build
build: ## Compile home-assistant-mcp with version info from git
	@echo "==> building..."
	go build -ldflags "-X github.com/katbyte/go-kt/version.GitCommit=${GIT_COMMIT} -X github.com/katbyte/go-kt/version.Version=${GIT_VERSION}"

install: ## Install home-assistant-mcp into GOPATH/bin with version info from git
	@echo "==> installing..."
	go install -ldflags "-X github.com/katbyte/go-kt/version.GitCommit=${GIT_COMMIT} -X github.com/katbyte/go-kt/version.Version=${GIT_VERSION}" .

docker: ## Build the home-assistant-mcp container image with version info from git
	@echo "==> building docker image..."
	docker build --build-arg VERSION=${GIT_VERSION} --build-arg COMMIT=${GIT_COMMIT} -t home-assistant-mcp .

tools: $(ACTIONLINT) $(GOFUMPT) $(GOLANGCI_LINT) $(GOLANGCI_LINT_MODULES) $(MARKDOWNLINT) $(SHELLCHECK) $(TYPOS) $(YAMLLINT) $(ZIZMOR) ## Install all pinned dev tools into .tools/bin

##@ SDK generation (sdk/pandorest)
spec: ## Write the socket commands and the web API's addresses into api-defs/ from a checkout of Home Assistant at the release: make spec SOURCE=../core
	@test -n "$(SOURCE)" || (echo "SOURCE is the checkout of Home Assistant to read: make spec SOURCE=../core" && exit 1)
	@go run ./sdk/pandorest spec $(SOURCE)

generate: pandorest-import pandorest-generate ## Import both documents into api-defs/, then generate sdk/homeassistant and sdk/homeassistantweb

pandorest-import: ## Import each document in api-defs/ (the highest release) into its definitions beside it
	@echo "==> importing the documents into api-defs/..."
	go run ./sdk/pandorest import

pandorest-generate: ## Generate sdk/homeassistant and sdk/homeassistantweb from their definitions in api-defs/
	@echo "==> generating sdk/homeassistant and sdk/homeassistantweb from api-defs/..."
	go run ./sdk/pandorest generate

pandorest-diff: ## Report what each document changes against its checked-in definitions
	@go run ./sdk/pandorest diff -quiet

##@ Formatting
fmt: $(GOFUMPT) $(GOLANGCI_LINT) ## Fix Go formatting (gofmt, gofumpt, goimports)
	@echo "==> Fixing source code with gofmt..."
	find . -name '*.go' | grep -v vendor | xargs gofmt -s -w
	@echo "==> Fixing source code with gofumpt..."
	find . -name '*.go' | grep -v vendor | xargs $(GOFUMPT) -w
	@echo "==> Fixing imports with golangci-lint (goimports)..."
	$(GOLANGCI_LINT) fmt -E goimports ./...

goimports: $(GOLANGCI_LINT) ## Fix imports with golangci-lint (goimports)
	@echo "==> Fixing imports with golangci-lint (goimports)..."
	$(GOLANGCI_LINT) fmt -E goimports ./...

##@ Linting & Dependencies
# markdown checked by markdownlint: every .md the repo owns
MARKDOWN_INPUTS='*.md' 'api-defs/**/*.md' 'docs/**/*.md' '.github/**/*.md'

lint: $(GOLANGCI_LINT_MODULES) ## Check source code with the golangci linters (incl. azproviderlint)
	@echo "==> Checking source code against linters..."
	$(GOLANGCI_LINT_MODULES) run ./...

actionlint: $(ACTIONLINT) $(SHELLCHECK) ## Check GitHub workflows with actionlint (incl. shellcheck on run blocks)
	@echo "==> Checking workflows with actionlint..."
	@$(ACTIONLINT) -shellcheck=$(SHELLCHECK)

lint-fix: $(GOLANGCI_LINT_MODULES) ## Fix source code with all golangci linters
	@echo "==> Checking source code against linters (applying autofixes)..."
	$(GOLANGCI_LINT_MODULES) run --fix ./...

yamllint: $(YAMLLINT) ## Check YAML files with yamllint (config in .yamllint.yml)
	@echo "==> Checking YAML files with yamllint..."
	@$(YAMLLINT) -s .

shellcheck: $(SHELLCHECK) ## Check shell scripts with shellcheck
	@echo "==> Checking shell scripts with shellcheck..."
	@$(SHELLCHECK) .scripts/*.sh

zizmor: $(ZIZMOR) ## Audit GitHub workflows for security issues with zizmor
	@echo "==> Auditing workflows with zizmor..."
	@$(ZIZMOR) .

gencheck: generate ## Check that the definitions and the generated SDK match the spec (regenerate, then diff)
	@test -z "$$(git status --porcelain -- api-defs sdk/homeassistant sdk/homeassistantweb)" || \
		(git status --short -- api-defs sdk/homeassistant sdk/homeassistantweb; echo; \
		echo "api-defs/ or a generated SDK is stale. Run 'make generate' and commit."; exit 1)

apicheck: ## Check that the definitions match the documents and every operation has a method in its generated SDK
	@echo "==> Checking API coverage of the generated SDKs..."
	@go run ./sdk/pandorest check -quiet

typos: $(TYPOS) ## Check spelling in code and docs with typos (config in .typos.toml)
	@echo "==> Checking spelling with typos..."
	@$(TYPOS) || \
		(echo; echo "Spelling errors found. Fix them with 'make typos-fix', or add false positives (names, API words) to .typos.toml."; exit 1)

typos-fix: $(TYPOS) ## Fix spelling errors found by typos
	@$(TYPOS) --write-changes

markdownlint: $(MARKDOWNLINT) ## Check the repo's markdown with markdownlint (config in .markdownlint.yml)
	@echo "==> Checking markdown with markdownlint..."
	@$(MARKDOWNLINT) $(MARKDOWN_INPUTS)

depscheck: ## Check that go.mod/go.sum and vendor/ are in sync
	@echo "==> Checking source code with go mod tidy..."
	@go mod tidy
	@git diff --exit-code -- go.mod go.sum || \
		(echo; echo "Unexpected difference in go.mod/go.sum files. Run 'go mod tidy' command or revert any go.mod/go.sum changes and commit."; exit 1)
	@echo "==> Checking source code with go mod vendor..."
	@go mod vendor
	@git diff --compact-summary --exit-code -- vendor || \
		(echo; echo "Unexpected difference in vendor/ directory. Run 'go mod vendor' command or revert any go.mod/go.sum/vendor changes and commit."; exit 1)
	@echo "==> Checking .tools/go.mod with go mod tidy..."
	@cd .tools && go mod tidy
	@git diff --exit-code -- .tools/go.mod .tools/go.sum || \
		(echo; echo "Unexpected difference in .tools/go.mod/go.sum. Run 'cd .tools && go mod tidy' and commit."; exit 1)
	@echo "==> Checking .tools/.custom-gcl.yml golangci-lint version matches .tools/go.mod..."
	@modv=$$(cd .tools && go list -m -f '{{.Version}}' github.com/golangci/golangci-lint/v2); \
		gclv=$$(grep '^version:' .tools/.custom-gcl.yml | awk '{print $$2}'); \
		[ "$$modv" = "$$gclv" ] || \
		(echo; echo "golangci-lint version mismatch: .tools/go.mod has $$modv but .tools/.custom-gcl.yml has $$gclv - update .custom-gcl.yml to match."; exit 1)

##@ Testing
test: build ## Run tests
	go test ./... -timeout ${TEST_TIMEOUT}

test-sdk: ## Run the SDK tests (acceptance/homeassistant) against a Home Assistant .scripts/testenv.sh started
	@[ -n "${HOME_ASSISTANT_SERVER}" ] && [ -n "${HOME_ASSISTANT_TOKEN}" ] || \
		(echo 'HOME_ASSISTANT_SERVER and HOME_ASSISTANT_TOKEN must be set (eval "$$(make testenv-up)"); or use "make testacc"'; exit 1)
	go test -tags acceptance -count=1 ./acceptance/homeassistant/... -timeout ${TEST_TIMEOUT} -v

test-tools: ## Run the tool tests (acceptance/tools) against a Home Assistant .scripts/testenv.sh started
	@[ -n "${HOME_ASSISTANT_SERVER}" ] && [ -n "${HOME_ASSISTANT_TOKEN}" ] || \
		(echo 'HOME_ASSISTANT_SERVER and HOME_ASSISTANT_TOKEN must be set (eval "$$(make testenv-up)"); or use "make testacc"'; exit 1)
	go test -tags acceptance -count=1 ./acceptance/tools/... -timeout ${TEST_TIMEOUT} -v

# each suite gets its own Home Assistant and broker: the SDK tests make and remove things of their own, which would trample what the tool
# suite expects to find. A suite runs on the container (.scripts/testenv.sh) or, named haos-, on Home Assistant OS in a QEMU machine
# (.scripts/haosenv.sh). The SDK suite's ports sit 100 above the tool suite's, and the OS's 200 above the container's, so all four run at once.
# live SUITE [EXTRA ENV] [GO TEST ARGS] - start its Home Assistant, run one suite (sdk is acceptance/homeassistant, tools is acceptance/tools),
# remove it. The clean-up is set before the start, so a start that fails takes down what it got running too.
define live
	@echo "==> $(1)..."
	@set -e; \
		env=".testenv-$(1).sh"; \
		case "$(1)" in haos-*) script=.scripts/haosenv.sh; offset=200 ;; *) script=.scripts/testenv.sh; offset=0 ;; esac; \
		case "$(1)" in *sdk) offset=$$((offset + 100)); folder=homeassistant ;; *) folder=tools ;; esac; \
		export HOME_ASSISTANT_TEST_CONTAINER=home-assistant-mcp-$(1) HOME_ASSISTANT_TEST_DATA=$${HOME}/.cache/home-assistant-mcp/testenv/$(1) HOME_ASSISTANT_TEST_PORT=$$((18123 + offset)) $(2); \
		trap 'st=$$?; [ $$st -eq 0 ] || '"$$script"' logs; '"$$script"' down; rm -f '"$$env"'; exit $$st' EXIT; \
		$$script up | grep '^export' > "$$env"; \
		. ./"$$env"; \
		go test -tags acceptance -count=1 ./acceptance/$$folder/... -timeout ${TEST_TIMEOUT} -v $(3)
endef

testacc-sdk: ## SDK tests against a throwaway Home Assistant container
	$(call live,sdk)

testacc-tools: ## Tool tests against a throwaway Home Assistant container
	$(call live,tools)

testacc-haos-sdk: ## SDK tests against a throwaway Home Assistant OS in a QEMU machine
	$(call live,haos-sdk)

testacc-haos-tools: ## Tool tests against a throwaway Home Assistant OS in a QEMU machine
	$(call live,haos-tools)

haos-disk: ## Make the disk the Home Assistant OS machines start from, which their first run otherwise makes: a download and a few minutes' install
	@.scripts/haosenv.sh prepare

ACCEPTANCE=sdk tools haos-sdk haos-tools

testacc: haos-disk ## Run all four live suites at once, each against its own Home Assistant: two on the container, two on Home Assistant OS
	@pids=""; for s in $(ACCEPTANCE); do $(MAKE) --no-print-directory testacc-$$s > .testacc-$$s.log 2>&1 & pids="$$pids $$!:$$s"; done; \
		failed=0; for p in $$pids; do if wait $${p%%:*}; then echo "==> $${p#*:}: passed"; else echo "==> $${p#*:}: failed, its output is in .testacc-$${p#*:}.log"; failed=1; fi; done; \
		exit $$failed

# the file the shape of every answer is kept in, named after the list of commands of the highest release there is, so one not there yet is made
ANSWERS?=$(CURDIR)/$(subst -methods-,-answers-,$(lastword $(sort $(wildcard api-defs/homeassistant-methods-*.json))))

# and the web API's, named the same way after its own document
WEB_ANSWERS?=$(CURDIR)/$(subst -openapi-,-answers-,$(lastword $(sort $(wildcard api-defs/homeassistantweb-openapi-*.json))))

# one suite after another, since each merges what it heard into the same files; Home Assistant OS answers some commands with more than a container
answers: haos-disk ## Run all four live suites noting what each command and each address of the web API answers into api-defs/*-answers-<release>.json, for make spec to type the clients with
	$(call live,sdk,HOME_ASSISTANT_TEST_ANSWERS=$(ANSWERS) HOME_ASSISTANT_TEST_WEB_ANSWERS=$(WEB_ANSWERS))
	$(call live,tools,HOME_ASSISTANT_TEST_ANSWERS=$(ANSWERS))
	$(call live,haos-sdk,HOME_ASSISTANT_TEST_ANSWERS=$(ANSWERS) HOME_ASSISTANT_TEST_WEB_ANSWERS=$(WEB_ANSWERS))
	$(call live,haos-tools,HOME_ASSISTANT_TEST_ANSWERS=$(ANSWERS))

# Coverage has to span all three suites or it lies: the unit tests alone report
# a fraction for tools/, because almost everything real happens in the live
# suites behind the acceptance tag. Each writes binary coverage into its own
# directory and covdata merges them, which is stdlib tooling rather than a
# third-party merger.
COVERDIR?=.coverage
COVERPKG=./tools/...,./sdk/...,./lib/...,./cli/...
SDKS=/sdk/homeassistant(web)?/
COVERDIRS=$(COVERDIR)/unit,$(COVERDIR)/sdk,$(COVERDIR)/tools

cover: ## Run every suite with coverage and report the total
	@rm -rf $(COVERDIR)
	@mkdir -p $(COVERDIR)/unit $(COVERDIR)/sdk $(COVERDIR)/tools
	@echo "==> unit..."
	@go test -count=1 -coverpkg=$(COVERPKG) ./tools/ ./cli/ ./sdk/... ./lib/... \
		-args -test.gocoverdir=$(CURDIR)/$(COVERDIR)/unit >/dev/null
	@$(MAKE) --no-print-directory cover-sdk
	@$(MAKE) --no-print-directory cover-tools
	@go tool covdata textfmt -i=$(COVERDIRS) -o=$(COVERDIR)/coverage.all
	@# the two SDKs are generated, one mechanical method per operation; the suites
	@# exercise the ones the tools rely on and the read sweep every GET, so the
	@# total is for the hand-written code and the SDK gets a line of its own
	@# (the per-package figures below include it)
	@grep -Ev '$(SDKS)' $(COVERDIR)/coverage.all > $(COVERDIR)/coverage.out
	@(head -1 $(COVERDIR)/coverage.all; grep -E '$(SDKS)' $(COVERDIR)/coverage.all) > $(COVERDIR)/coverage-sdk.out
	@echo
	@go tool cover -func=$(COVERDIR)/coverage.out | tail -1
	@printf 'generated SDK:\t\t\t\t\t\t(statements)\t%s\n' "$$(go tool cover -func=$(COVERDIR)/coverage-sdk.out | tail -1 | awk '{print $$NF}')"
	@echo "==> per package"
	@go tool covdata percent -i=$(COVERDIRS)

cover-sdk:
	$(call live,sdk,,-coverpkg=$(COVERPKG) -args -test.gocoverdir=$(CURDIR)/$(COVERDIR)/sdk)

cover-tools:
	$(call live,tools,,-coverpkg=$(COVERPKG) -args -test.gocoverdir=$(CURDIR)/$(COVERDIR)/tools)

cover-html: cover ## Run every suite with coverage and open the HTML report
	@go tool cover -html=$(COVERDIR)/coverage.out

testenv-up: ## Start a throwaway Home Assistant and broker (eval "$$(make testenv-up)")
	@.scripts/testenv.sh up

testenv-down: ## Remove the throwaway Home Assistant and broker
	@.scripts/testenv.sh down

check-all: build test testacc lint actionlint yamllint shellcheck typos markdownlint depscheck gencheck apicheck ## Run build + tests (incl. live) + all linters + depscheck

.PHONY: default all help fmt goimports build docker generate pandorest-import pandorest-generate pandorest-diff spec lint lint-fix actionlint yamllint shellcheck zizmor typos typos-fix markdownlint gencheck apicheck depscheck check-all install tools test test-sdk test-tools testacc testacc-sdk testacc-tools answers cover cover-html testenv-up testenv-down
