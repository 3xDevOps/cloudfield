#!/bin/sh
# The shards of make test-kvm (vm.mk, KVM_SHARD): every TestKVM test runs in
# exactly one, every name a shard lists is a test, and kvm.yml runs each.
set -eu

cd "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)/.."

fail() {
	echo "kvm-shards-test: $*" >&2
	exit 1
}

shards=$(sed -n 's/^KVM_SHARDS := //p' vm.mk)
[ -n "$shards" ] || fail "vm.mk has no KVM_SHARDS"
matrix=$(sed -n 's/^ *shard: \[\(.*\)\]$/\1/p' .github/workflows/kvm.yml | tr -d ,)
[ "$matrix" = "$shards" ] || fail "kvm.yml runs the shards [$matrix], vm.mk defines [$shards]"

# One line per test, "<package> <name>", from every package make test-kvm
# takes.
tests=$(for dir in $(grep -rl --include='*_test.go' -E '^//go:build .*kvm' internal | sed 's|/[^/]*$||' | sort -u); do
	sed -n "s|^func \(TestKVM[A-Za-z0-9_]*\)(.*|./$dir \1|p" "$dir"/*_test.go
done)
[ -n "$tests" ] || fail "found no TestKVM test"

# One line per test a shard runs, "<shard> <package> <name>".
picked=
for shard in $shards; do
	cmd=$(make -n test-kvm KVM_SHARD="$shard" | grep 'go test ') || fail "make -n test-kvm KVM_SHARD=$shard printed no go test"
	run=$(printf '%s\n' "$cmd" | sed -n "s/.* -run '\([^']*\)'.*/\1/p")
	skip=$(printf '%s\n' "$cmd" | sed -n "s/.* -skip '\([^']*\)'.*/\1/p")
	pkgs=$(printf '%s\n' "$cmd" | sed "s/.*' *//")
	[ -n "$run" ] && [ -n "$pkgs" ] || fail "$shard: no -run pattern or no package in: $cmd"
	mine=$(for pkg in $pkgs; do
		printf '%s\n' "$tests" | awk -v pkg="$pkg" -v run="$run" -v skip="$skip" -v shard="$shard" \
			'$1 == pkg && $2 ~ run && (skip == "" || $2 !~ skip) { print shard, $1, $2 }'
	done)
	[ -n "$mine" ] || fail "$shard runs no test"
	case $run in
	'^TestKVM('*')$')
		names=${run#'^TestKVM('}
		for name in $(printf '%s\n' "${names%')$'}" | tr '|' ' '); do
			printf '%s\n' "$mine" | grep -q " TestKVM$name\$" || fail "$shard names TestKVM$name, which is no test in $pkgs"
		done
		;;
	esac
	picked="$picked$mine
"
done

printf '%s\n' "$tests" | while read -r pkg name; do
	in=$(printf '%s' "$picked" | awk -v pkg="$pkg" -v name="$name" '$2 == pkg && $3 == name { printf "%s ", $1 }')
	case $in in
	'') fail "$pkg $name runs in no shard" ;;
	*' '*' ') fail "$pkg $name runs in more than one shard: $in" ;;
	esac
done

echo "kvm-shards-test: ok"
