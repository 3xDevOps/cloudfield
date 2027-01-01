# The guest kernel session VMs boot and the tests that boot VMs. The
# Makefile includes this file; docs/testing.md, "VM tests".

.PHONY: kernel test-kvm

# The guest kernel session VMs boot (images/kernel). It builds in a Debian
# pinned by digest whose packages come from a dated snapshot, so a rebuild
# gives the same bytes. The kernel source tarball is cached outside the tree.
KERNEL_IMAGE    := debian:trixie-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2
KERNEL_SNAPSHOT := 20261110T000000Z
KERNEL_CACHE    ?= $(HOME)/.cache/cloudfield/kernel
KERNEL_PACKAGES := bc bison ca-certificates curl flex gcc libc6-dev libelf-dev make xz-utils

# The packages whose test files carry the `kvm` build tag, minus KVM_SKIP.
# Assigned lazily - only `test-kvm` reads it.
KVM_PKGS = $(filter-out $(KVM_SKIP),$(shell \
  grep -rl --include='*_test.go' -E '^//go:build .*kvm' . \
  | xargs -n1 dirname | sed -e 's|^\./||' -e 's|^|./|' | sort -u))

# KVM_SHARD runs one part of `test-kvm`; CI runs each on a runner of its own
# (kvm.yml). A shard whose name starts with scheduler takes tests of
# KVM_SCHEDULER_PKG and one whose name starts with workerdisks tests of
# KVM_WORKERDISKS_PKG, agents runs KVM_AGENTS_PKG, whose test also needs the
# integration tag and the image `make agents-image` builds, packages runs
# every package without shards of its
# own, and the others take tests of KVM_VM_PKG. A shard with a KVM_TESTS_
# list runs those tests, as alternatives after ^TestKVM; vm-rest, scheduler
# and workerdisks run every other test of their package, which is where a
# test with a new name lands.
# scripts/kvm-shards-test.sh fails unless each test is in exactly one. The
# table under "VM tests" in docs/testing.md spells the lists out: change
# both together.
KVM_SHARDS := sleepwake checkout memory mid state vm-rest scheduler-claim scheduler-mid scheduler workerdisks-export workerdisks agents packages
KVM_VM_PKG := ./internal/runtime/vm
KVM_SCHEDULER_PKG := ./internal/scheduler
KVM_WORKERDISKS_PKG := ./internal/workerdisks
KVM_AGENTS_PKG := ./internal/server
KVM_TESTS_sleepwake := SleepWakeChain
KVM_TESTS_checkout  := BootForCaptureCommitsAStoppedVMsWork|CheckoutLivesOnTheVMDisk|GitServiceBesideAFullSession|PreparedCheckoutDiskOutlivesItsLastCheckout|DockerAnswersRightAfterLaunch
KVM_TESTS_memory    := ColdMemoryReturnsToTheHost|BuildCacheReturnsToTheHost|SaveWritesOnlyWhatTheSessionUses|IdleMemoryAtBootCeilings|ASparesSwitchAtProductionSize
KVM_TESTS_mid       := GuestConsoleFloodStaysBounded|BrowserInTheSessionVM|BrowserPagesSurviveASave|Network|SaveOfAFullVMNeverReachesTheUnitsMemoryLimit|ASaveKeepsItsLiftedMemoryLimitWhenSystemdAppliesTheUnitAgain|AResumeAfterASnapshotGivesTheUnitItsMemoryLimitBack|ASwitchedSpareIsTheSessionAColdStartMakes|AGuestWithAnOlderHelperSleepsAndWakesUnpunched
KVM_TESTS_state     := LoginFilesAreCurrentAcrossVMs|SavesAVMAnOlderServerLeftPaused|DiskUseFollowsWhatTheGuestKeeps|ClosedSessionStartsAgainFromItsDisks|GuestFullOfMemoryKeepsItsVM|HomeReadsFast|CacheStartsFromTheMembersLastSession|SaveEnvironmentWhileTheTerminalRuns|TeamSessionKeepsNamedValuesOnItsDisks|APinnedLoginRewriteIsNeverEmpty|ACaptureTakenBackHaltsTheSessionInMemory
KVM_TESTS_scheduler-claim := ALaunchClaimsAPausedSpare
KVM_TESTS_scheduler-mid   := EnhancedAgentOutlivesCommandsThatFillTheSessionsMemory|IdleSessionHaltsInMemoryAndWakesAtOnce|AReleaseRemovesAHaltedVMAndResumeBuildsOne|AClaimReturnsBeforeItsAgentTakesTheTask|DiskLimitFailsWritesAndKeepsTheSession|ARestartTakesUpHaltedSessions|ARestartKeepsAHaltedSpareForTheNextLaunch|ServerStopDoesNotWaitOnHaltedVMs|AHaltedSpareIsRemovedWithoutItsGuest
KVM_TESTS_workerdisks-export := WorkerDisksExportAFinishedSessionThroughItsMachine
ifneq ($(KVM_SHARD),)
ifeq ($(filter $(KVM_SHARD),$(KVM_SHARDS)),)
$(error KVM_SHARD is $(KVM_SHARD); it is one of: $(KVM_SHARDS))
endif
ifeq ($(KVM_SHARD),packages)
KVM_SKIP += $(KVM_VM_PKG) $(KVM_SCHEDULER_PKG) $(KVM_WORKERDISKS_PKG) $(KVM_AGENTS_PKG)
else ifeq ($(KVM_SHARD),agents)
KVM_PKGS := $(KVM_AGENTS_PKG)
KVM_TAGS := kvm,integration
else
ifneq ($(filter scheduler%,$(KVM_SHARD)),)
KVM_PKGS := $(KVM_SCHEDULER_PKG)
KVM_PKG_SHARDS := $(filter scheduler%,$(KVM_SHARDS))
else ifneq ($(filter workerdisks%,$(KVM_SHARD)),)
KVM_PKGS := $(KVM_WORKERDISKS_PKG)
KVM_PKG_SHARDS := $(filter workerdisks%,$(KVM_SHARDS))
else
KVM_PKGS := $(KVM_VM_PKG)
KVM_PKG_SHARDS := $(filter-out scheduler% workerdisks%,$(KVM_SHARDS))
endif
ifneq ($(KVM_TESTS_$(KVM_SHARD)),)
KVM_RUN := ^TestKVM($(KVM_TESTS_$(KVM_SHARD)))$$
else
KVM_SKIP_TESTS := ^TestKVM($(subst $(subst ,, ),|,$(strip $(foreach s,$(KVM_PKG_SHARDS),$(KVM_TESTS_$(s))))))$$
endif
endif
endif

# What `test-kvm` boots: the guest kernel `make kernel` builds and the image
# the test VMs run.
KVM_KERNEL ?= $(CURDIR)/$(DIST)/cloudfield-vmlinux-x86_64
KVM_IMAGE  ?= ghcr.io/cloudfield-ai/cloudfield-standard:latest

# apt runs as root in the container; the outputs are handed back to the
# invoking user.
kernel:
	@mkdir -p $(DIST) '$(KERNEL_CACHE)'
	docker run --rm \
		-v '$(CURDIR)/images/kernel':/src:ro -v '$(CURDIR)/$(DIST)':/out -v '$(KERNEL_CACHE)':/cache \
		-e KERNEL_CACHE=/cache $(KERNEL_IMAGE) sh -euc '\
		printf "Types: deb\nURIs: http://snapshot.debian.org/archive/debian/$(KERNEL_SNAPSHOT)\nSuites: trixie\nComponents: main\nSigned-By: /usr/share/keyrings/debian-archive-keyring.gpg\nCheck-Valid-Until: no\n" \
			> /etc/apt/sources.list.d/debian.sources; \
		apt-get update -qq; \
		DEBIAN_FRONTEND=noninteractive apt-get install -qq --no-install-recommends $(KERNEL_PACKAGES) >/dev/null; \
		sh /src/build.sh /out/cloudfield-vmlinux-x86_64; \
		chown $(shell id -u):$(shell id -g) /out/cloudfield-vmlinux-x86_64 /out/cloudfield-vmlinux-x86_64.config /cache/*'
	sh images/kernel/source.sh . '$(KERNEL_CACHE)' '$(DIST)' "$$(sha256sum $(DIST)/cloudfield-vmlinux-x86_64 | cut -d' ' -f1)"
	@echo 'built $(DIST)/cloudfield-vmlinux-x86_64 and its -source.tar'

# The `kvm`-tagged tests boot real Cloud Hypervisor VMs, so they need root
# on a host with /dev/kvm and `make kernel` first. The test binaries and the
# server are static because they also run inside the VMs. Only the TestKVM
# tests run: the helper's unit tests reap every child of the test binary,
# the VM monitor's too. KVM_RUN replaces the -run pattern and KVM_SKIP_TESTS
# is passed to -skip. The server and
# the disks go in a new private directory: root starts that server, so no
# other user may be able to replace it. That directory is a new XFS with
# reflink, which session VMs need of the data directory, in a sparse file of
# KVM_DISK beside it, so the tests run the same on a host whose own
# filesystem is another. Its loop device reads and writes the file
# directly: through the page cache every block would be cached twice. With
# discard, what the tests delete leaves the file, which otherwise only
# grows towards KVM_DISK on the host's disk.
KVM_DISK    ?= 48G
KVM_TIMEOUT ?= 40m
KVM_TAGS    ?= kvm

test-kvm:
	@[ "$$(id -u)" = 0 ] && [ -c /dev/kvm ] || { echo 'make test-kvm: run it as root on a host with /dev/kvm' >&2; exit 1; }
	@for tool in cloud-hypervisor qemu-img mkfs.ext4 mkfs.xfs filefrag /usr/libexec/virtiofsd; do \
		command -v $$tool >/dev/null || { echo "make test-kvm: $$tool not found" >&2; exit 1; }; done
	@[ -s '$(KVM_KERNEL)' ] || { echo 'make test-kvm: no kernel at $(KVM_KERNEL); run make kernel or set KVM_KERNEL' >&2; exit 1; }
	dir=$$(mktemp -d "$${TMPDIR:-/tmp}/cloudfield-kvm.XXXXXX") && truncate -s $(KVM_DISK) "$$dir.xfs" && mkfs.xfs -q -m reflink=1 "$$dir.xfs" && \
		loop=$$(losetup --find --show --direct-io=on "$$dir.xfs") && \
		trap 'umount "$$dir" || umount -l "$$dir"; losetup -d "$$loop"; rm -rf "$$dir" "$$dir.xfs"' EXIT && mount -o discard "$$loop" "$$dir" && \
		mkdir "$$dir/engine" && CGO_ENABLED=0 go build -o "$$dir/cloudfield-server" ./cmd/cloudfield-server && \
		CGO_ENABLED=0 TMPDIR="$$dir" \
		CLOUDFIELD_TEST_KERNEL='$(KVM_KERNEL)' CLOUDFIELD_TEST_IMAGE='$(KVM_IMAGE)' \
		CLOUDFIELD_VM_TEST_KERNEL='$(KVM_KERNEL)' CLOUDFIELD_VM_TEST_DIR="$$dir/engine" \
		CLOUDFIELD_VM_TEST_SERVER="$$dir/cloudfield-server" CLOUDFIELD_AGENTS_IMAGE='$(AGENTS_IMAGE)' \
		go test -count=1 -p 1 -timeout=$(KVM_TIMEOUT) -tags $(KVM_TAGS) -run '$(or $(KVM_RUN),^TestKVM)' $(if $(KVM_SKIP_TESTS),-skip '$(KVM_SKIP_TESTS)') $(KVM_PKGS)
