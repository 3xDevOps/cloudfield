#!/bin/sh
# Makefile: wire/ is a Go module of its own, which no ./... pattern at the
# root reaches. `make test` runs its tests once: when the caller names no
# packages, and not in each run that names its own. `make vet`, `make lint`
# and `make proto` each enter it too.
set -eu
cd "$(dirname "$0")/.."
# The commands as they run outside CI, where go test is not wrapped.
unset GITHUB_EVENT_NAME

fail() {
	echo "wire-make-test: $1" >&2
	exit 1
}

# has <what make would run> <text>: one of its lines holds the text.
has() {
	case $1 in
	*"$2"*) return 0 ;;
	esac
	return 1
}

has "$(make -n test)" 'cd wire && go test' || fail 'make test does not run the wire tests'
has "$(make -n test TEST_SKIP=./internal/store)" 'cd wire && go test' ||
	fail 'make test with packages left out does not run the wire tests'
if has "$(make -n test TEST_PKGS=./internal/store)" 'cd wire'; then
	fail 'make test with named packages runs the wire tests again'
fi
has "$(make -n vet)" 'cd wire && go vet ./...' || fail 'make vet does not vet wire/'
has "$(make -n lint | grep -F 'cd wire')" 'golangci-lint' || fail 'make lint does not lint wire/'
proto=$(make -n proto)
for dir in wire/link/v1 wire/worker/v1 wire/helper/v1; do
	has "$proto" "\"out\":\"$dir\"" || fail "make proto does not generate $dir"
done
echo "wire-make-test: ok"
