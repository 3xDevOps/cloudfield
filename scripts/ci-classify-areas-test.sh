#!/bin/sh
# ci-classify-areas.sh: each area is false only for paths it cannot see.
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
script="$script_dir/ci-classify-areas.sh"

expect() {
	mode=$1
	want=$2
	shift 2
	got=$(printf '%s\n' "$@" | sh "$script" "$mode")
	if [ "$got" != "$want" ]; then
		echo "ci-classify-areas-test: $mode [$*] gave $got, wanted $want" >&2
		exit 1
	fi
}

expect web true web/src/app.tsx
expect web true web/package.json
expect web true internal/store/a.go web/src/app.tsx
expect web true cmd/aether/main.go
expect web true internal/localgw/gateway.go
expect web false internal/store/store.go
expect web false cmd/aether-server/main.go docs/testing.md
expect web false android/app/build.gradle.kts desktop/main.js
expect web false docs/testing.md README.md
expect web true Makefile
expect web true go.mod
expect web true .github/workflows/ci.yml
expect web true scripts/ci-classify-areas.sh
expect web false scripts/install.sh
expect web true unknown/dir/file

expect go false web/src/app.tsx
expect go false web/package.json web/bun.lock
expect go false web/e2e/foo.spec.ts docs/testing.md
expect go false docs/testing.md README.md
expect go true web/embed.go
expect go true web/public/cloudfield-favicon.svg
expect go true web/public/icons/favicon-32.png
expect go true web/src/components/ui/agent-glyph.tsx
expect go false web/src/components/ui/button.tsx
expect go true docs/harnesses.md
expect go true docs/agents.md
expect go true docs/embed.go
expect go true docs/install.md

# Every Go file under web, docs or android, and every file there Go code
# names by a relative path, is a Go input. The node_modules comparison skips
# without bun install, which build-and-test runs after its tests.
repo=$script_dir/..
read_by_go=$(git -C "$repo" grep -hoE '"(\.\./)+(web|docs|android)/[^"]+"' -- '*.go' |
	sed -E 's|^"(\.\./)+||; s|"$||' | grep -v '/node_modules/' | sort -u)
[ -n "$read_by_go" ] || { echo "ci-classify-areas-test: found no web, docs or android file read by Go code" >&2; exit 1; }
set -f
for path in $read_by_go $(git -C "$repo" ls-files 'web/*.go' 'docs/*.go' 'android/*.go'); do
	expect go true "$path"
done
set +f
expect go true web/src/app.tsx internal/store/store.go
expect go true internal/store/store.go
expect go true Makefile
expect go true go.mod
expect go true .github/workflows/ci.yml
expect go true .github/actions/go-cache/action.yml
expect go true scripts/install.sh
expect go false android/README.md
expect go true unknown/dir/file

expect caches false internal/store/store.go web/src/app.tsx docs/testing.md
expect caches false android/app/src/main/AndroidManifest.xml images
expect caches true internal/store/store.go go.sum
expect caches true .github/workflows/ci.yml
expect caches true images/browser/Dockerfile
expect caches true web/public/fonts/LICENSE-jetbrains-mono-nfm.txt
expect caches true web/src/fonts/jetbrains-mono-nfm-regular.woff2
expect caches true web/package.json
expect caches true desktop/package-lock.json
expect caches true android/app/build.gradle.kts
expect caches true android/gradle/libs.versions.toml

expect vm true internal/runtime/vm/engine.go
expect vm true internal/guest/helper/main_linux.go
expect vm true internal/vmimage/store.go
expect vm true images/kernel/config-x86_64
expect vm true internal/scheduler/vm_sessions.go
expect vm true internal/scheduler/acp_end.go
expect vm true internal/scheduler/acp_keeper.go
expect vm true internal/server/vmruntime.go
expect vm true internal/sshd/sync_vm.go
expect vm true internal/runtime/managed_exec.go
expect vm true internal/acpkeeper/term_linux.go
expect vm true internal/egress/proxy.go
expect vm true internal/fleetsession/creates.go
expect vm true internal/workercheck/checktest/checktest.go
expect vm true internal/gitengine/checkout_vm.go
expect vm true internal/egress/proxy_vm_test.go
expect vm true docs/testing.md go.sum
expect vm true vm.mk
expect vm true .github/workflows/kvm.yml
expect vm true cmd/aether-server/vm.go
expect vm false internal/runtime/docker.go internal/runtime/runtime.go internal/scheduler/environment.go
expect vm false cmd/aether-server/main.go
expect vm false internal/scheduler/envmerge.go web/src/app.tsx docs/testing.md
expect vm false images/standard/Dockerfile .github/workflows/ci-suite.yml Makefile

# Every package the KVM tests compile is in the vm list or here, with the
# reason the merge queue need not boot VMs for it, so a new dependency of
# the VM code is a decision rather than a silent skip.
not_vm='
internal/runtime: the Docker runtime; the vm list names the files the VM engine shares
internal/coordtransport: the VM engine reads two of its constants
internal/protocol: reached only through coordtransport
internal/store: reached only through coordtransport
internal/artifact: the controller verifies and restores encrypted blocks from files, covered by the disk and backup tests without booting a VM
internal/contextlevel: reached only through the store; it computes Assistant context levels in code, with no VM
internal/shadow: reached only through the store; it records the picks of the Assistant in code, with no VM
internal/ops: reached only through the unit tests in the scheduler of the tools of the Assistant
internal/templates: reached only through ops
internal/peer: the store uses the same lookup records and limits for every runtime
internal/domain: data types; the gitengine and guest helper unit tests cover how the guest uses them
internal/edge/proto: reached only through coordtransport
internal/hostproto: only TestLockLeaseIsTheHostGrace in internal/guest/home reads it, to compare two constants without a VM
internal/secretscan: reached only through coordtransport
internal/events: data types; the gitengine and guest helper unit tests cover how the guest uses them
internal/overlay: the server side of live sync; only the unit tests of the guest helper use it, without a VM
internal/linear: a leaf URL parser reached only through protocol
internal/portable: the export file format, reached only through protocol
internal/browser: the client of the browser companion, the same over Docker and VMs; the VM engine only relays its socket
internal/carry: computes the paths hidden in a carried session home, one list for Docker and VMs; the VM side of the hiding is internal/hosthome, in the vm list, and a change here waits for the nightly VM run
internal/carry/carrytest: test fakes the scheduler package unit tests use; the KVM tests do not
internal/children: the subsession service the scheduler package unit tests build for a held start, the same for Docker and VMs; the KVM tests do not use it
internal/secretscreen: pure text, the secret screening of what internal/carry records about a held push or a failed start, the same for Docker and VMs
internal/carry/credscan: the git configuration scan internal/carry, the scheduler, gitengine and the guest helper run, the same for Docker and VMs; their unit tests cover it without a VM
internal/carry/reason: the words of the carried-session decision, data only
internal/class: pure classification of calls, questions and permission requests, the same for Docker and VMs
internal/operator: parses the same local settings and resolves the same limits for every runtime without starting a VM
internal/scheduler: the vm list names the files that restart a killed agent and start its keeper, which the KVM tests in it cover; a change elsewhere in it waits for the nightly VM run
internal/acphost: the ACP client, the same over Docker and VMs
internal/acphost/acpmock: the mock agent the scheduler tests run
internal/harness: agent profiles, the same over Docker and VMs
internal/adapter: reached only through the scheduler
internal/agentstatus: reached only through the scheduler
internal/attribution: reached only through the scheduler
internal/codexapp: reached only through the scheduler
internal/codexapp/codexmock: reached only through the scheduler
internal/collab: reached only through the scheduler
internal/control: reached only through the scheduler
internal/coord: reached only through the scheduler
internal/coordcli: reached only through the scheduler
internal/coordhooks: reached only through the scheduler
internal/cost: reached only through the scheduler
internal/ctxlock: reached only through the scheduler
internal/envname: reached only through the scheduler
internal/evidence: reached only through the scheduler
internal/fallback: reached only through the scheduler
internal/hostproc: reached only through the scheduler; its tests read a fake /proc and the real one, with no VM
internal/github: reached only through the scheduler
internal/jsonc: reached only through the scheduler
internal/memberhome: the VM engine takes one function from it, which its unit tests cover
internal/memory: reached only through the scheduler
internal/memstore: reached only through the store, whose types it holds
internal/memfile: reached only through the store, which hands MEMORY.md its rules
internal/mirror: reached only through the scheduler
internal/overlap: reached only through the scheduler
internal/permissions: reached only through the scheduler
internal/profile: reached only through the scheduler
internal/ptyhost: reached only through the scheduler
internal/push: reached only through the scheduler
internal/quota: reached only through the scheduler
internal/secretscreen: the scheduler screens side question text on the server, the same for Docker and VMs
internal/secretstore: reached only through the scheduler
internal/shellquote: reached only through the scheduler
internal/signing: reached only through the scheduler
internal/signinfile: reached only through the scheduler
internal/stoplog: reached only through the scheduler; it times and logs the steps of a server stop, with no VM
internal/store/storetest: reached only through the scheduler
internal/watch: reached only through the scheduler
internal/grant: reached only through the scheduler, by way of watch relays
internal/memberevent: reached only through the scheduler, by way of watch; it routes member events in code, with no VM
internal/selfupdate: the VM engine, gitengine and the scheduler take only the server command name a hint prints, which its unit tests cover
internal/macinstall: reached only through selfupdate
internal/serverunit: reached only through the scheduler, for the restart command a hint prints
internal/ops: reached only through a scheduler unit test of the assistant screen reads, with no VM
internal/templates: reached only through ops
internal/sshd: fleetlink and hostlink take only LoadOrCreateHostKey from it, which its unit tests cover
internal/serversetup: hostlink takes only CheckKVM from it for the report of a host, which its unit tests cover
internal/hostprobe: the self-test of fleetlink reads the machine through it, and the session path tests give it an empty folder, with no VM
internal/approvals: reached only through sshd
internal/assistant: reached only through sshd
internal/assistant/setup: reached only through sshd
internal/assistant/tools: reached only through sshd
docs: reached only through the tools of the Assistant, by way of sshd
internal/connection: reached only through sshd
internal/dictation: reached only through sshd
internal/edge/agent: reached only through sshd
internal/edge/client: reached only through sshd
internal/forgewrite: reached only through sshd
internal/linear/api: reached only through sshd
internal/memberrule: reached only through sshd
internal/preference: reached only through sshd
internal/present: reached only through sshd
internal/runrepo: reached only through sshd
internal/serverlog: reached only through sshd
internal/serverupdate: reached only through sshd
internal/timeline: reached only through sshd
internal/wake: reached only through sshd
'
cd "$script_dir/.."
kvm_files=$(grep -rl --include='*_test.go' -E '^//go:build .*kvm' internal)
for file in $kvm_files; do
	expect vm true "$file"
done
kvm_pkgs=$(printf '%s\n' "$kvm_files" | sed 's|/[^/]*$||; s|^|./|' | sort -u)
# An assignment, so set -e stops the test when go list fails.
deps=$(GOOS=linux go list -deps -test -tags kvm -f '{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}' $kvm_pkgs)
for dir in $(printf '%s\n' "$deps" | sort -u); do
	pkg=${dir#"$PWD"/}
	case $not_vm in *"
$pkg: "*) continue ;;
	esac
	if [ "$(printf '%s/x.go\n' "$pkg" | sh "$script" vm)" != true ]; then
		echo "ci-classify-areas-test: the KVM tests compile $pkg; add it to vm in ci-classify-areas.sh, or to not_vm here with the reason it needs no VM run" >&2
		exit 1
	fi
done

for mode in web go caches vm; do
	got=$(sh "$script" "$mode" </dev/null)
	if [ "$got" != true ]; then
		echo "ci-classify-areas-test: $mode empty stdin gave $got, wanted true" >&2
		exit 1
	fi
	got=$(printf '\n' | sh "$script" "$mode")
	if [ "$got" != true ]; then
		echo "ci-classify-areas-test: $mode blank line gave $got, wanted true" >&2
		exit 1
	fi
done
