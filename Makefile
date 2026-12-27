# Aether build and release automation.
#
# Requires GNU make and Go 1.26+. The Go binaries cross-compile with nothing
# beyond that toolchain (pure Go, CGO_ENABLED=0 throughout), but `make
# release` also builds the dashboard, which needs Bun and Node, and the
# Android APK, which needs Docker.

MODULE  := github.com/3xDevOps/cloudfield
# Both reach shell command lines - the linker flags here, the Windows resource
# arguments in `release` - and a git tag may legally contain a quote, a
# semicolon or a $. CI builds a pull request's own head with its own tags, so
# filter each where it is read: a hostile tag name truncates instead of
# executing. Anything left empty falls back below.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | tr -cd 'A-Za-z0-9.+_-')
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null | tr -cd 'A-Za-z0-9')
# The release's signed build and hotfix numbers, taken only from the make
# command line (make RELEASE_BUILD=412 RELEASE_HOTFIX=0), never from the
# environment. Unset is 0; anything but one run of digits stops the build
# before it reaches a shell.
nodigits = $(subst 0,,$(subst 1,,$(subst 2,,$(subst 3,,$(subst 4,,$(subst 5,,$(subst 6,,$(subst 7,,$(subst 8,,$(subst 9,,$(1)))))))))))
release_number = $(if $(filter command line,$(origin $(1))),$(if $(and $(filter 1,$(words $($(1)))),$(if $(call nodigits,$($(1))),,1)),$($(1)),$(error $(1) must be a non-negative integer)),0)
BUILD_NUMBER  := $(call release_number,RELEASE_BUILD)
HOTFIX_NUMBER := $(call release_number,RELEASE_HOTFIX)
VERSION := $(or $(VERSION),dev)
COMMIT  := $(or $(COMMIT),unknown)
LDFLAGS := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.Build=$(BUILD_NUMBER) \
	-X $(MODULE)/internal/version.Hotfix=$(HOTFIX_NUMBER)

DIST := dist
BUN  := bun
NODE := node
E2E_ARGS ?=

# The companion carries Chromium, its OS libraries and fonts. No host browser
# or display service participates. Keep these limits aligned with server
# admission and internal/runtime/docker_browser.go.
BROWSER_IMAGE ?= aether/browser:test
BROWSER_RUN = docker run --rm --init --user 1000:1000 \
	--network none --ipc private --shm-size 512m --read-only \
	--cap-drop ALL --security-opt no-new-privileges=true \
	--security-opt 'seccomp=$(CURDIR)/internal/runtime/browser_seccomp.json' \
	--cpus 1 --memory 1536m --memory-swap 1536m --pids-limit 256 \
	--tmpfs /tmp:rw,nosuid,nodev,size=536870912,mode=1777 \
	--entrypoint node '$(BROWSER_IMAGE)'

# The pinned agent CLIs the real-agent suite runs, on the standard image.
# docs/testing.md, "Real agents against a mock model".
AGENTS_IMAGE ?= aether/agents:test
AGENTS_BASE  ?= ghcr.io/3xdevops/aether-standard:latest

# The aether-edge image, built for this machine's architecture with the
# build arguments the release passes. docs/edge.md, "In a container".
EDGE_IMAGE ?= aether/edge:test

# The Go version go.mod pins: the `toolchain` line when it names one, else the
# `go` directive. `toolchain default` is legal and names no version, so only a
# goX.Y value counts. Assigned lazily - only `lint` reads it.
GO_TOOLCHAIN = $(shell awk ' \
  $$1 == "toolchain" && $$2 ~ /^go[0-9]/ { t = $$2 } \
  $$1 == "go" && $$2 ~ /^[0-9]/ { g = "go" $$2 } \
  END { print (t != "" ? t : g) }' go.mod)

# The packages whose test files carry the `integration` build tag, minus
# INTEGRATION_SKIP. Assigned lazily - only `test-integration` reads it. The
# sed pair is not a no-op: grep implementations differ on whether the paths
# start with ./, and `go test` needs the ./ to see a directory, not a module.
INTEGRATION_PKGS = $(filter-out $(INTEGRATION_SKIP),$(shell \
  grep -rl --include='*_test.go' -E '^//go:build .*integration' . \
  | xargs -n1 dirname | sed -e 's|^\./||' -e 's|^|./|' | sort -u))

# Every package, minus TEST_SKIP. Assigned lazily - only `test` reads it.
TEST_PKGS = $(filter-out $(TEST_SKIP),$(shell go list ./... | sed 's|^$(MODULE)|.|'))

# Race detector for `test`, which CI runs with it on every event; set this
# empty for a quick local pass. -parallel 16 lets the tests that
# wait on a timer or a socket overlap instead of queueing behind GOMAXPROCS.
TEST_RACE ?= -race

# With -race, leaves the SQLite library's transpiled C and scrypt, a pure
# function, uninstrumented: every other package keeps the race detector and
# checkptr, and so does the SQLite driver, but for checkptr, so a race on data
# passed to the database is still found.
RACE_GCFLAGS = \
	-gcflags='modernc.org/sqlite/...=-d=checkptr=0' \
	-gcflags='modernc.org/sqlite/lib=-race=0' \
	-gcflags='modernc.org/libc/...=-race=0' \
	-gcflags='modernc.org/memory=-race=0' \
	-gcflags='modernc.org/mathutil=-race=0' \
	-gcflags='golang.org/x/crypto/scrypt=-race=0' \
	-gcflags='golang.org/x/crypto/pbkdf2=-race=0'

# Release matrix. The server and the edge are Linux-only by design; the CLI
# additionally ships for macOS and Windows clients.
SERVER_PLATFORMS := linux/amd64 linux/arm64
EDGE_PLATFORMS   := linux/amd64 linux/arm64
CLI_PLATFORMS    := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

# Windows release inputs. The client's PE carries a VERSIONINFO resource, an
# icon and an application manifest. Without them the file names no publisher,
# product or version, and Defender's classifiers score an unsigned,
# metadata-less Go binary as a dropper - the download is blocked and the
# binary is quarantined on first run. See docs/install.md.
#
# goversioninfo writes a .syso the Go linker picks up for the matching
# GOOS/GOARCH, so this needs no Windows toolchain and no cgo.
GOVERSIONINFO  := github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.7.0
WINVERSIONINFO := packaging/windows/versioninfo.json
WINMANIFEST    := packaging/windows/aether.manifest
WINICON        := desktop/build/icon.ico

# A VERSIONINFO resource versions itself with four numbers, so the tag's x.y.z
# is taken and any pre-release suffix dropped; a tree with no release tag in
# reach versions the resource 0.0.0. The full `git describe` output still
# reaches the resource's Comments field, and `aether version` remains the
# authority. Assigned lazily - only `release` reads these.
WIN_VERSION = $(or $(shell printf '%s' '$(VERSION)' | sed -n 's/^v\{0,1\}\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\).*/\1/p'),0.0.0)
WIN_MAJOR   = $(word 1,$(subst ., ,$(WIN_VERSION)))
WIN_MINOR   = $(word 2,$(subst ., ,$(WIN_VERSION)))
WIN_PATCH   = $(word 3,$(subst ., ,$(WIN_VERSION)))

# The Android shell. No runner has an Android SDK and none should install one,
# so the APK is built in a container pinned by digest - the same one a
# contributor builds in. Gradle's dependency cache lives outside the tree and
# survives between builds. See docs/install.md and CONTRIBUTING.md.
ANDROID_IMAGE       := ghcr.io/cirruslabs/android-sdk@sha256:f9b3ea9ed2b5fc9522adae82c7b4622ab7aa54207ef532c8e615a347dca08f31
ANDROID_GRADLE_HOME ?= $(HOME)/.cache/aether/android-gradle
# --offline makes Gradle resolve every dependency from that cache and fail
# where one is missing; CI passes it first so a build does not wait on a
# package site.
ANDROID_GRADLE_FLAGS ?=
ANDROID_APKSIGNER   := /opt/android-sdk-linux/build-tools/36.0.0/apksigner
ANDROID_AAPT2       := /opt/android-sdk-linux/build-tools/36.0.0/aapt2

# The container runs as the invoking user so build outputs are not root-owned,
# which leaves HOME unwritable - Gradle needs both HOME and GRADLE_USER_HOME
# pointed at the mounted cache.
ANDROID_RUN = docker run --rm \
	-u $$(id -u):$$(id -g) \
	-v '$(CURDIR)/android':/src -w /src \
	-v '$(ANDROID_GRADLE_HOME)':/gradle \
	-e HOME=/gradle -e GRADLE_USER_HOME=/gradle

# Android installs an update only when its versionCode is above the installed
# one, so the number has to rise with every release. A commit count does not,
# across branches: a hotfix tagged off a shorter branch scores below the
# release it fixes. scripts/android-version-code.sh derives it from the tag,
# or from RELEASE_BUILD and RELEASE_HOTFIX when either is set, and carries
# the formulas and their ceilings. An unsigned or debug APK can never install
# over a release, so an untagged tree builds code 1 rather than failing; a
# signed build, or one given a build, refuses a tag or build the script
# cannot use, in the recipe below. Assigned lazily - only `android` reads it.
ANDROID_BUILD_ARGS = $(if $(filter-out 0,$(BUILD_NUMBER) $(HOTFIX_NUMBER)),'$(BUILD_NUMBER)' '$(HOTFIX_NUMBER)')
ANDROID_CODE_ARGS = '$(VERSION)' $(ANDROID_BUILD_ARGS)
ANDROID_VERSION_CODE = $(or $(shell sh scripts/android-version-code.sh $(ANDROID_CODE_ARGS) 2>/dev/null),1)

# versionName is a label Android never compares, but Play prints it in the
# store listing and Android prints it in the phone's app info, where the tag's
# leading v reads as part of the number.
ANDROID_VERSION_NAME = $(VERSION:v%=%)

# The APK carries the CLI as a native library so Android extracts it with the
# execute bit; the app runs it as its local gateway in Aether Edge mode. One
# build per ABI the app ships, Android ABI name before the Go platform.
# android/amd64 links only through cgo, so x86_64 (emulators, Chromebooks)
# gets a static linux/amd64 executable, which Android's kernel runs with no
# dynamic linker; the app hands it Android's CA directories through
# SSL_CERT_DIR.
ANDROID_CLI_ABIS := arm64-v8a:android/arm64 x86_64:linux/amd64
ANDROID_JNILIBS  := android/app/src/main/jniLibs

# The dashboard and that CLI are built in containers pinned by digest too, so
# `make android` needs Docker and nothing else, as before. The Go image is the
# toolchain go.mod pins and the Bun image the version web/.bun-version pins;
# android-cli refuses to run when either has moved without the other. Bun
# crashes running Next's TypeScript step, so Next runs on Node like the CI
# dashboard job: the Bun binary is copied out of its image into the Node one.
# Their module and build caches live outside the tree, like Gradle's.
ANDROID_GO_VERSION  := 1.26.11
ANDROID_GO_IMAGE    := golang:$(ANDROID_GO_VERSION)@sha256:6e59e17a20f13c102e49d82dffab66d41cffe6c266b225d82794328aea859ab5
ANDROID_BUN_VERSION := 1.3.14
ANDROID_BUN_IMAGE   := oven/bun:$(ANDROID_BUN_VERSION)@sha256:e10577f0db68676a7024391c6e5cb4b879ebd17188ab750cf10024a6d700e5c4
ANDROID_NODE_IMAGE  := node:22@sha256:0e5f906573693feaa1e21057ebdcfdb5bd5021f050b2dc7c9deceb629c7da2a8
ANDROID_CLI_CACHE   ?= $(HOME)/.cache/aether/android-cli
ANDROID_CLI_RUN = docker run --rm \
	-u $$(id -u):$$(id -g) \
	-v '$(CURDIR)':/src \
	-v '$(ANDROID_CLI_CACHE)':/cache -e HOME=/cache

# Release signing comes from the environment, never the tree: a keystore path
# and the three secrets beside it. Without them the APK and the bundle come
# out unsigned and are named for it, so a PR's build can never be mistaken for
# a release asset. The release workflow refuses to run at all when the secrets
# are missing.
ifneq ($(ANDROID_KEYSTORE_FILE),)
ANDROID_SIGNING := -v '$(ANDROID_KEYSTORE_FILE)':/keystore:ro \
	-e ANDROID_KEYSTORE_FILE=/keystore \
	-e ANDROID_KEYSTORE_PASSWORD -e ANDROID_KEY_ALIAS -e ANDROID_KEY_PASSWORD
ANDROID_APK   := aether-android.apk
ANDROID_APK_NEW := cloudfield-android.apk
ANDROID_AAB   := aether-android.aab
ANDROID_BUILT := release.apk
else
ANDROID_SIGNING :=
ANDROID_APK   := aether-android-unsigned.apk
ANDROID_APK_NEW := cloudfield-android-unsigned.apk
ANDROID_AAB   := aether-android-unsigned.aab
ANDROID_BUILT := release-unsigned.apk
endif

.PHONY: all build proto chatgpt-plugin claude-connector agents-image browser-image browser-smoke edge-image test test-shards test-shards-1of2 test-shards-2of2 test-shard-rest test-shards-1of4 test-shards-2of4 test-shards-3of4 test-shards-4of4 test-shard-rest-of-8 test-wire test-store test-agents test-integration test-integration-apart test-e2e test-edge-upgrade test-scripts test-native-hooks vet lint vet-client lint-workflows vulncheck fmt-check public-audit dashboard android android-cli android-debug release release-binaries deploy clean

all: build

# The guest kernel and the tests that boot VMs, in a file of their own so
# CI's vm area (scripts/ci-classify-areas.sh) can name them.
include vm.mk

build: dashboard
	CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' -o $(DIST)/ ./cmd/aether-server ./cmd/aether ./cmd/aether-edge

browser-image:
	docker build --tag '$(BROWSER_IMAGE)' --file images/browser/Dockerfile .

edge-image:
	docker build --tag '$(EDGE_IMAGE)' --file images/edge/Dockerfile \
		--build-arg VERSION='$(VERSION)' --build-arg COMMIT='$(COMMIT)' \
		--build-arg RELEASE_BUILD='$(BUILD_NUMBER)' --build-arg RELEASE_HOTFIX='$(HOTFIX_NUMBER)' .

# A working Ubuntu kernel/user-namespace AppArmor policy is a prerequisite;
# sandbox failures fail this gate, never trigger an unconfined fallback.
# Run the exact image intended for publication, without source/home mounts.
browser-smoke:
	$(BROWSER_RUN) /opt/aether-browser/smoke.mjs
	$(BROWSER_RUN) --test /opt/aether-browser/companion.test.mjs

# In CI (GITHUB_EVENT_NAME set) go test runs through scripts/go-test-ci.sh,
# which in the merge queue runs a failed test once more.
GO_TEST_CMD = $(if $(GITHUB_EVENT_NAME),sh '$(CURDIR)/scripts/go-test-ci.sh',go test)
GO_TEST = $(GO_TEST_CMD) $(TEST_RACE)$(if $(TEST_RACE), $(RACE_GCFLAGS))$(if $(TEST_P), -p $(TEST_P)) -parallel 16 -timeout 20m

# wire/ is a module of its own, which ./... does not reach. A caller that
# names its packages, as each shard of CI's unit tests does, leaves it to
# the one that does not.
test: $(if $(filter file,$(origin TEST_PKGS)),test-wire)
	$(GO_TEST) $(TEST_PKGS)

test-wire:
	cd wire && $(GO_TEST) ./...

# `make test` in four processes, for packages where one is slow: a test
# that does not call t.Parallel runs alone in its process, on one CPU however
# many there are. `make -j4 test-shards TEST_PKGS=./internal/scheduler` runs
# the four at once. Each process takes the tests whose names end in a letter
# of one TEST_SHARDS range; the last skips every range instead, so a test of
# any name runs in exactly one of them. The last letter, because a third of
# internal/scheduler's test time is in names that start with A.
# test-shards-1of2 and test-shards-2of2 are half of the processes each, for
# two machines.
TEST_SHARDS = a-e f-n o-s
empty :=
space := $(empty) $(empty)
TEST_SHARD_TARGETS = $(TEST_SHARDS:%=test-shard-%) test-shard-rest
test-shards: $(TEST_SHARD_TARGETS)
test-shards-1of2: $(wordlist 1,2,$(TEST_SHARD_TARGETS))
test-shards-2of2: $(wordlist 3,$(words $(TEST_SHARD_TARGETS)),$(TEST_SHARD_TARGETS))
test-shard-rest:
	$(GO_TEST) -skip '[$(subst $(space),,$(TEST_SHARDS))]$$' $(TEST_PKGS)
test-shard-%:
	$(GO_TEST) -run '[$*]$$' $(TEST_PKGS)

# The same tests in eight processes, two on each of four machines: each
# process above cut in two, the last again skipping every range.
TEST_SHARDS_8 = a-d e f-m n o-r s t
TEST_SHARD_8_TARGETS = $(TEST_SHARDS_8:%=test-shard-%) test-shard-rest-of-8
test-shards-1of4: $(wordlist 1,2,$(TEST_SHARD_8_TARGETS))
test-shards-2of4: $(wordlist 3,4,$(TEST_SHARD_8_TARGETS))
test-shards-3of4: $(wordlist 5,6,$(TEST_SHARD_8_TARGETS))
test-shards-4of4: $(wordlist 7,8,$(TEST_SHARD_8_TARGETS))
test-shard-rest-of-8:
	$(GO_TEST) -skip '[$(subst $(space),,$(TEST_SHARDS_8))]$$' $(TEST_PKGS)

# internal/store under the race detector, as the two halves of CI's
# store-tests job run it between them.
test-store:
	+$(MAKE) test-shards TEST_RACE=-race TEST_PKGS=./internal/store

# The `integration`-tagged tests (real Docker, real git), in the packages that
# carry them - the unit tests are `make test`'s job. CI shards it with
# INTEGRATION_PKGS, INTEGRATION_SKIP, INTEGRATION_RUN, and
# INTEGRATION_SKIP_PATTERN. The run and skip patterns are optional; they are
# quoted so the shell does not interpret their metacharacters.
# A non-empty INTEGRATION_NORACE turns the race detector off; with it on,
# RACE_GCFLAGS applies, as in `test`.
# INTEGRATION_SHARDS is a number of processes to spread each package's tests
# over, all running at once (scripts/go-test-shards.sh); `test-agents` reads
# it too.
INTEGRATION_EXEC = $(if $(INTEGRATION_SHARDS),-exec "sh '$(CURDIR)/scripts/go-test-shards.sh' $(INTEGRATION_SHARDS)")
INTEGRATION_GO_TEST = $(GO_TEST_CMD) $(if $(INTEGRATION_NORACE),,-race $(RACE_GCFLAGS)) -timeout=30m -tags integration $(INTEGRATION_EXEC)

# The watchdog test re-executes systemd, which fails container starts in the
# other packages, so unless INTEGRATION_RUN picks tests it runs alone, after.
WATCHDOG_TEST = ^TestRootWatchdogFreezes
WATCHDOG_APART = $(if $(INTEGRATION_RUN),,$(filter ./internal/hostfreeze,$(INTEGRATION_PKGS)))
INTEGRATION_SKIP_ALL = $(INTEGRATION_SKIP_PATTERN)$(if $(WATCHDOG_APART),$(if $(INTEGRATION_SKIP_PATTERN),|)$(WATCHDOG_TEST))

test-integration:
	$(INTEGRATION_GO_TEST) $(INTEGRATION_PKGS) \
		$(if $(INTEGRATION_RUN),-run '$(INTEGRATION_RUN)') \
		$(if $(INTEGRATION_SKIP_ALL),-skip '$(INTEGRATION_SKIP_ALL)')$(if $(WATCHDOG_APART),; status=$$?; \
		$(INTEGRATION_GO_TEST) ./internal/hostfreeze -run '$(WATCHDOG_TEST)' \
			$(if $(INTEGRATION_SKIP_PATTERN),-skip '$(INTEGRATION_SKIP_PATTERN)') || status=1; \
		exit $$status)

# One package's integration tests, each top-level test in a process of its
# own, one per CPU and at most six at once (scripts/go-test-apart.sh), for tests that wait on
# containers more than they compute. INTEGRATION_PKGS names the one package
# and INTEGRATION_RUN the tests.
test-integration-apart:
	sh scripts/go-test-apart.sh $(INTEGRATION_PKGS) '$(INTEGRATION_RUN)' $(if $(INTEGRATION_NORACE),,-race $(RACE_GCFLAGS)) -tags integration

agents-image:
	docker build --tag '$(AGENTS_IMAGE)' --build-arg 'BASE=$(AGENTS_BASE)' --file images/agents/Dockerfile .

# Real Claude Code, Codex and OpenCode runs in AGENTS_IMAGE against a mock model. It
# needs Docker and real git, and `make agents-image` first.
test-agents:
	AETHER_AGENTS_IMAGE='$(AGENTS_IMAGE)' $(GO_TEST_CMD) $(if $(INTEGRATION_NORACE),,-race $(RACE_GCFLAGS)) -count=1 -timeout=40m -tags integration $(INTEGRATION_EXEC) \
		-run '^(TestIntegrationRealAgents|TestIntegrationSilentModelParksAsPossibleStall|TestIntegrationClaudeEnhancedSleepsAndWakes|TestIntegrationAlwaysAllowAnswersClaudeCodesPermissionRequests|TestIntegrationWaitWakesASleeper|TestIntegrationRefusedWakeIsKept|TestIntegrationClaudeQueuedMessage|TestIntegrationRealCodexEnhancedUsageLimit|TestIntegrationRealCodexEnhancedSession|TestIntegrationRealCodexStartsBesideSavedConversations|TestIntegrationALimitNoticeReachesRunningAgents)$$' -v ./internal/server

# The dashboard end-to-end suite drives the built SPA in a real browser
# against a real `aether gui` gateway and a real aether-server, so it runs on
# the binaries `build` produces: the CLI serves the dashboard out of its own
# embedded web/dist. It needs Docker, real git, and Playwright's browser
# (`cd web && bunx playwright install chromium`, once).
test-e2e: build
	cd web && $(BUN) run test:e2e $(E2E_ARGS)

# TestEdgeUpgrade updates real edge containers with scripts/edge-update.sh,
# from the previous release through failed and migrating test builds of this
# tree (docs/testing.md, "Edge upgrade qualification"). It needs root,
# Docker Engine 27 or later with Compose 2.19 or later and buildx, jq,
# curl, and git history with tags.
test-edge-upgrade:
	go test -count=1 -timeout=25m -tags edgeupgrade -run '^TestEdgeUpgrade$$' -v ./internal/edge/edgetest/

# The shell scripts in scripts/ have hermetic tests of their own: every
# external command they call is stubbed, so nothing here touches the network,
# a real host, or a real release. edge-nginx-test.sh runs a real nginx on
# loopback when one is installed, and skips otherwise.
test-scripts:
	cd desktop && node --test
	sh scripts/install-test.sh
	sh scripts/go-test-apart-test.sh
	sh scripts/release-proof-test.sh
	sh scripts/kvm-shards-test.sh
	sh scripts/kernel-source-test.sh
	sh scripts/install-sysbox-test.sh
	sh scripts/deploy-test.sh
	sh scripts/publish-release-test.sh
	sh scripts/publish-pointer-test.sh
	sh scripts/promote-plan-test.sh
	sh scripts/nightly-plan-test.sh
	sh scripts/nightly-prune-test.sh
	sh scripts/create-release-tag-test.sh
	sh scripts/release-tag-commit-test.sh
	sh scripts/edge-attestation-test.sh
	sh scripts/edge-channel-takes-test.sh
	sh scripts/require-admin-test.sh
	sh scripts/release-ci-check-test.sh
	sh scripts/release-hotfix-test.sh
	sh scripts/release-tag-path-test.sh
	sh scripts/android-version-code-test.sh
	sh scripts/android-verify-signature-test.sh
	sh scripts/ci-classify-areas-test.sh
	sh scripts/ci-queue-verdict-test.sh
	sh scripts/ci-reap-queue-runs-test.sh
	sh scripts/ci-fail-fast-test.sh
	sh scripts/go-test-shards-test.sh
	sh scripts/go-test-ci-test.sh
	sh scripts/wire-make-test.sh
	sh scripts/edge-go-version-test.sh
	sh scripts/bump-agent-pins-test.sh
	sh scripts/edge-nginx-test.sh
	sh scripts/edge-update-test.sh
	sh scripts/chatgpt-plugin-test.sh
	sh scripts/claude-connector-test.sh
	sh scripts/team-limit-measure-test.sh

# Native adapter lifecycle regressions use Node 22.13+ built-ins only.
test-native-hooks:
	$(NODE) --experimental-vm-modules --test internal/coordhooks/native_pi_omp_lifecycle_test.mjs internal/coordhooks/native_opencode_lifecycle_test.mjs internal/agentstatus/native_opencode_v1_status_test.mjs internal/agentstatus/native_opencode_v2_status_test.mjs

vet:
	go vet ./...
	go vet -tags edgeupgrade ./internal/edge/edgetest/
	go vet -tags kvm $(KVM_PKGS)
	cd wire && go vet ./...

# golangci-lint cannot decode export data produced by a Go newer than the one
# that built it, so on a host whose default Go is ahead of go.mod's toolchain
# it fails before linting anything. Run it under the toolchain go.mod pins,
# which is what CI lints with too: setup-go installs the `go` directive's
# version and the default GOTOOLCHAIN=auto re-execs into the `toolchain` line.
# Go downloads that toolchain on demand, so no local setup is needed.
GOLANGCI_LINT_MODULE = github.com/golangci/golangci-lint/v2@v2.10.1
GOLANGCI_LINT = GOTOOLCHAIN=$(or $(GO_TOOLCHAIN),$(error go.mod has no go or toolchain version to pin the linter to)) \
	go run $(subst @,/cmd/golangci-lint@,$(GOLANGCI_LINT_MODULE))

# `run` ignores unknown keys in .golangci.yml, so verify it first, against the
# schema in the pinned module rather than one fetched from golangci-lint.run.
lint:
	$(GOLANGCI_LINT) config verify \
		--schema "file://$$(go env GOMODCACHE)/$(GOLANGCI_LINT_MODULE)/jsonschema/golangci.next.jsonschema.json"
	$(GOLANGCI_LINT) run
	$(GOLANGCI_LINT) run --build-tags edgeupgrade ./internal/edge/edgetest/
	$(GOLANGCI_LINT) run --build-tags kvm $(KVM_PKGS)
	cd wire && $(GOLANGCI_LINT) run
	$(MAKE) vet-client

# The client ships for Windows and macOS too. Before the push to main, whose
# Windows job vets and tests it there and whose release build compiles it
# for both, nothing type-checks it or its tests for either: a test that
# builds on Linux alone fails the Windows job after it has merged. The packages are listed for the system they are vetted for, under the
# toolchain go.mod pins, as the linter runs, and without cgo, as the release
# is built. Only the system changes: a file for one of the arm64 builds alone
# is first compiled by that push's release build.
vet-client:
	set -e; for os in windows darwin; do \
		pkgs=$$(GOOS=$$os CGO_ENABLED=0 GOTOOLCHAIN=$(GO_TOOLCHAIN) go list -deps -f '{{if .Module}}{{if .Module.Main}}{{.ImportPath}}{{end}}{{end}}' ./cmd/aether); \
		if printf '%s\n' "$$pkgs" | grep -Fxq '$(MODULE)/internal/artifact'; then \
			echo "$$os client depends on the server's VM recovery storage" >&2; exit 1; \
		fi; \
		GOOS=$$os CGO_ENABLED=0 GOTOOLCHAIN=$(GO_TOOLCHAIN) go vet $$pkgs; \
	done

lint-workflows:
	@command -v shellcheck >/dev/null 2>&1 || { \
		echo "make lint-workflows: shellcheck not found - install ShellCheck (https://www.shellcheck.net/) and add it to PATH to check workflow shell scripts" >&2; \
		exit 1; \
	}
	go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12

# Advisory: the two Moby CVEs reachable through the Docker SDK have no fixed
# release, and govulncheck has no suppression flag, so this target exits
# non-zero until upstream ships a fix. See docs/security.md.
vulncheck:
	go run golang.org/x/vuln/cmd/govulncheck@v1.8.0 ./...

# The generated API code of the VM helper (internal/guest/guestpb), of the
# link between a host and its primary (internal/hostproto/hostpb) and of
# the worker protocol (wire/link/v1, wire/worker/v1, wire/helper/v1). buf
# compiles the .proto in Go, so this needs no protoc; every tool is pinned
# here.
buf_template = {"version":"v2","plugins":[ \
  {"local":["go","run","google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11"],"out":"$(1)","opt":"paths=source_relative"}, \
  {"local":["go","run","google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2"],"out":"$(1)","opt":"paths=source_relative"}]}
proto:
	go run github.com/bufbuild/buf/cmd/buf@v1.75.0 generate --template '$(call buf_template,internal/guest/guestpb)' internal/guest/guestpb
	go run github.com/bufbuild/buf/cmd/buf@v1.75.0 generate --template '$(call buf_template,internal/hostproto/hostpb)' internal/hostproto/hostpb
	go run github.com/bufbuild/buf/cmd/buf@v1.75.0 generate --template '$(call buf_template,wire/link/v1)' wire/link/v1
	go run github.com/bufbuild/buf/cmd/buf@v1.75.0 generate --template '$(call buf_template,wire/worker/v1)' wire/worker/v1
	go run github.com/bufbuild/buf/cmd/buf@v1.75.0 generate --template '$(call buf_template,wire/helper/v1)' wire/helper/v1

fmt-check:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi

public-audit:
	sh scripts/public-audit.sh

# The server binary embeds web/dist (web/embed.go), so the static dashboard
# export is built before Go compiles. Bun installs dependencies; Node runs the
# Next build.
# The Android shell's unit tests, two release APKs and an app bundle, built in
# the pinned SDK container around the CLI that android-cli builds first. The
# APKs are for direct installs: cloudfield-android.apk is ai.cloudfield.android
# and aether-android.apk is the same source as io.aether.android, the id the
# app had before the rename. The bundle is what Google Play takes
# (docs/install.md) and is ai.cloudfield.android only. All are signed with the
# same key.
# scripts/android-verify-signature.sh runs in the same container, which is
# where apksigner, jarsigner and keytool live, and is given the keystore the
# build was handed so it can check who actually signed the two artifacts.
android: android-cli
	@mkdir -p $(DIST) '$(ANDROID_GRADLE_HOME)'
	@if [ -n '$(ANDROID_KEYSTORE_FILE)' ] && [ ! -f '$(ANDROID_KEYSTORE_FILE)' ]; then \
		echo 'make android: ANDROID_KEYSTORE_FILE does not name a file: $(ANDROID_KEYSTORE_FILE)' >&2; \
		exit 1; \
	fi
	@[ -z '$(ANDROID_SIGNING)$(ANDROID_BUILD_ARGS)' ] || sh scripts/android-version-code.sh $(ANDROID_CODE_ARGS) >/dev/null
	$(ANDROID_RUN) $(ANDROID_SIGNING) $(ANDROID_IMAGE) \
		./gradlew --console=plain $(ANDROID_GRADLE_FLAGS) test assembleCloudfieldRelease assembleAetherRelease bundleCloudfieldRelease \
			'-PaetherVersionName=$(ANDROID_VERSION_NAME)' -PaetherVersionCode=$(ANDROID_VERSION_CODE)
	cp android/app/build/outputs/apk/cloudfield/release/app-cloudfield-$(ANDROID_BUILT) $(DIST)/$(ANDROID_APK_NEW)
	cp android/app/build/outputs/apk/aether/release/app-aether-$(ANDROID_BUILT) $(DIST)/$(ANDROID_APK)
	cp android/app/build/outputs/bundle/cloudfieldRelease/app-cloudfield-release.aab $(DIST)/$(ANDROID_AAB)
	unzip -p $(DIST)/$(ANDROID_AAB) base/assets/cloudfield-notices.txt | cmp - android/app/build/generated/cloudfield-notices/cloudfield-notices.txt
	@for apk in $(ANDROID_APK_NEW) $(ANDROID_APK); do \
		unzip -p $(DIST)/$$apk assets/cloudfield-notices.txt | cmp - android/app/build/generated/cloudfield-notices/cloudfield-notices.txt || exit 1; \
		for pair in $(ANDROID_CLI_ABIS); do \
			lib=lib/$${pair%%:*}/libaether.so; \
			unzip -l $(DIST)/$$apk | grep -q " $$lib$$" || { \
				echo "make android: $(DIST)/$$apk does not contain $$lib" >&2; exit 1; }; \
		done; \
	done
	@for pair in $(ANDROID_APK_NEW):ai.cloudfield.android $(ANDROID_APK):io.aether.android; do \
		got=$$(docker run --rm -v '$(abspath $(DIST))':/dist:ro $(ANDROID_IMAGE) \
			$(ANDROID_AAPT2) dump packagename /dist/$${pair%%:*}) || exit 1; \
		[ "$$got" = "$${pair#*:}" ] || { \
			echo "make android: $(DIST)/$${pair%%:*} is package $$got, not $${pair#*:}" >&2; exit 1; }; \
	done
	@if [ -n '$(ANDROID_SIGNING)' ]; then \
		docker run --rm -v '$(abspath $(DIST))':/dist:ro \
			-v '$(CURDIR)/scripts':/scripts:ro $(ANDROID_SIGNING) \
			-e APKSIGNER=$(ANDROID_APKSIGNER) $(ANDROID_IMAGE) \
			sh -c 'sh /scripts/android-verify-signature.sh /dist/$(ANDROID_APK_NEW) /dist/$(ANDROID_AAB) && \
				sh /scripts/android-verify-signature.sh /dist/$(ANDROID_APK) /dist/$(ANDROID_AAB)' || exit 1; \
	else \
		echo 'make android: no ANDROID_KEYSTORE_FILE in the environment, so $(DIST)/$(ANDROID_APK) and $(DIST)/$(ANDROID_AAB) are unsigned and cannot be installed or released'; \
	fi

# A debuggable APK for a real phone. Gradle signs it with its own debug key,
# so `adb install` takes it and `chrome://inspect` can attach to its WebView -
# neither of which an unsigned release APK allows. It never updates over a
# released install, and a released APK never updates over it.
# See docs/dashboard-frontend.md.
android-debug: android-cli
	@mkdir -p $(DIST) '$(ANDROID_GRADLE_HOME)'
	$(ANDROID_RUN) $(ANDROID_IMAGE) ./gradlew --console=plain assembleAetherDebug
	cp android/app/build/outputs/apk/aether/debug/app-aether-debug.apk $(DIST)/aether-android-debug.apk
	@echo 'built $(DIST)/aether-android-debug.apk; install it with: adb install -r $(DIST)/aether-android-debug.apk'

android-cli:
	@[ 'go$(ANDROID_GO_VERSION)' = '$(GO_TOOLCHAIN)' ] || { \
		echo 'make android-cli: ANDROID_GO_IMAGE is Go $(ANDROID_GO_VERSION) but go.mod pins $(GO_TOOLCHAIN); move both together' >&2; exit 1; }
	@[ '$(ANDROID_BUN_VERSION)' = "$$(cat web/.bun-version)" ] || { \
		echo "make android-cli: ANDROID_BUN_IMAGE is Bun $(ANDROID_BUN_VERSION) but web/.bun-version pins $$(cat web/.bun-version); move both together" >&2; exit 1; }
	@mkdir -p '$(ANDROID_CLI_CACHE)'
	@mkdir -p '$(ANDROID_CLI_CACHE)/bin'
	docker run --rm --entrypoint cat $(ANDROID_BUN_IMAGE) /usr/local/bin/bun > '$(ANDROID_CLI_CACHE)/bin/bun'
	@chmod +x '$(ANDROID_CLI_CACHE)/bin/bun'
	$(ANDROID_CLI_RUN) -w /src/web -e PATH=/cache/bin:/usr/local/bin:/usr/bin:/bin $(ANDROID_NODE_IMAGE) \
		sh -c 'bun install --frozen-lockfile && bun run build'
	$(ANDROID_CLI_RUN) -w /src -e CGO_ENABLED=0 -e GOTOOLCHAIN=local $(ANDROID_GO_IMAGE) sh -c ' \
		for pair in $(ANDROID_CLI_ABIS); do \
			abi=$${pair%%:*}; platform=$${pair#*:}; \
			echo "building $(ANDROID_JNILIBS)/$$abi/libaether.so"; \
			GOOS=$${platform%/*} GOARCH=$${platform#*/} go build -trimpath -buildvcs=false -ldflags "$(LDFLAGS)" \
				-o $(ANDROID_JNILIBS)/$$abi/libaether.so ./cmd/aether || exit 1; \
		done; \
		dir=android/app/build/generated/cloudfield-notices; \
		mkdir -p "$$dir" && \
		sh scripts/go-notices.sh "$$dir/cloudfield-notices.txt" android $(foreach pair,$(ANDROID_CLI_ABIS),$(word 2,$(subst :, ,$(pair)))) && \
		cat web/dist/third-party-notices.txt >> "$$dir/cloudfield-notices.txt"'

# The ChatGPT plugin directory package (docs/chatgpt-plugin.md).
chatgpt-plugin:
	sh scripts/chatgpt-plugin.sh $(DIST)/aether-chatgpt-plugin.zip

# The Claude connector directory listing (docs/claude-connector.md).
claude-connector:
	sh scripts/claude-connector.sh $(DIST)/aether-claude-connector

dashboard:
	@command -v $(BUN) >/dev/null 2>&1 || { \
		echo "make dashboard: $(BUN) not found - install Bun 1.3+ (https://bun.sh) to build the dashboard in web/"; \
		exit 1; \
	}
	@command -v $(NODE) >/dev/null 2>&1 || { \
		echo "make dashboard: $(NODE) not found - install Node.js 22+ to build the Next dashboard in web/"; \
		exit 1; \
	}
	cd web && $(BUN) install --frozen-lockfile && $(BUN) run build

# Dev loop only: build the server for the target machine, install it, and
# restart the systemd service. Deliberately skips tests and CI - releases
# remain the quality gate. DEPLOY_HOST=user@server deploys remotely; unset
# deploys to this machine. See CONTRIBUTING.md.
deploy: dashboard
	sh scripts/deploy.sh

# Keep the local full release, including Android, while the release workflow
# builds Go lanes independently with SERVER_PLATFORMS, EDGE_PLATFORMS and
# CLI_PLATFORMS.
release: release-binaries
	@$(MAKE) release-notices android

.PHONY: release-notices
# The dashboard build and all platform binaries share this notice file.
release-notices:
	@mkdir -p $(DIST)
	sh scripts/go-notices.sh $(DIST)/cloudfield-notices.txt release $(sort $(SERVER_PLATFORMS) $(EDGE_PLATFORMS) $(CLI_PLATFORMS) android/arm64)
	cat web/dist/third-party-notices.txt >> $(DIST)/cloudfield-notices.txt
	cat internal/edge/service/templates/fonts/LICENSE-*.txt >> $(DIST)/cloudfield-notices.txt

# The Windows .syso files come first because the Windows CLI builds read
# them. Each build's output is captured so a failure prints whole.
release-binaries: dashboard
	@mkdir -p $(DIST)
	@job_dir=$$(mktemp -d); \
	trap 'rm -rf "$$job_dir" cmd/aether/resource_windows_*.syso' EXIT; \
	for platform in $(filter windows/%,$(CLI_PLATFORMS)); do \
		arch=$${platform#*/}; \
		if [ $$arch = arm64 ]; then armflag=-arm; else armflag=; fi; \
		echo "generating cmd/aether/resource_windows_$$arch.syso"; \
		go run $(GOVERSIONINFO) -64 $$armflag \
			-icon $(WINICON) -manifest $(WINMANIFEST) \
			-ver-major $(WIN_MAJOR) -ver-minor $(WIN_MINOR) -ver-patch $(WIN_PATCH) -ver-build 0 \
			-product-ver-major $(WIN_MAJOR) -product-ver-minor $(WIN_MINOR) -product-ver-patch $(WIN_PATCH) -product-ver-build 0 \
			-file-version '$(WIN_VERSION).0' -product-version '$(WIN_VERSION).0' \
			-comment '$(VERSION)' \
			-o cmd/aether/resource_windows_$$arch.syso $(WINVERSIONINFO) || exit 1; \
	done; \
	pids=""; jobs=""; failed=0; \
	for platform in $(SERVER_PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; \
		name=aether-server-$$os-$$arch; out=$(DIST)/$$name; \
		echo "building $$out"; \
		( CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o $$out ./cmd/aether-server \
			>"$$job_dir/$$name.log" 2>&1 ) & \
		pids="$$pids $$!"; jobs="$$jobs $$name"; \
	done; \
	for platform in $(EDGE_PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; \
		name=aether-edge-$$os-$$arch; out=$(DIST)/$$name; \
		echo "building $$out"; \
		( CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o $$out ./cmd/aether-edge \
			>"$$job_dir/$$name.log" 2>&1 ) & \
		pids="$$pids $$!"; jobs="$$jobs $$name"; \
	done; \
	for platform in $(CLI_PLATFORMS); do \
		os=$${platform%/*}; arch=$${platform#*/}; \
		ext=$$([ $$os = windows ] && echo .exe || echo ""); \
		name=aether-$$os-$$arch$$ext; out=$(DIST)/$$name; \
		echo "building $$out"; \
		( CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o $$out ./cmd/aether \
			>"$$job_dir/$$name.log" 2>&1 ) & \
		pids="$$pids $$!"; jobs="$$jobs $$name"; \
	done; \
	set -- $$jobs; \
	for pid in $$pids; do \
		name=$$1; shift; \
		if ! wait $$pid; then \
			echo "release: build failed: $$name" >&2; \
			sed 's/^/  /' "$$job_dir/$$name.log" >&2; \
			failed=1; \
		fi; \
	done; \
	exit $$failed

clean:
	rm -rf $(DIST) cmd/aether/resource_windows_*.syso \
		android/.gradle android/build android/app/build android/app/src/main/jniLibs
