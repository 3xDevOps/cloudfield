#!/bin/sh
# Run from the module root, with the same cgo setting and target platforms
# as the release. Do not collect test dependencies or the whole module cache.
set -eu
export LC_ALL=C CGO_ENABLED=0
out=$1
scope=$2
shift 2
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for platform do
	case "$scope:$platform" in
		edge:*) packages=./cmd/cloudfield-edge ;;
		release:linux/*) packages='./cmd/cloudfield ./cmd/cloudfield-server ./cmd/cloudfield-edge' ;;
		release:*|android:*) packages=./cmd/cloudfield ;;
		*) exit 2 ;;
	esac
	# The local wire module is part of Cloudfield. Resolve external modules
	# from the build list, so a nested module gets its own license.
	# shellcheck disable=SC2086
	GOOS=${platform%/*} GOARCH=${platform#*/} go list -deps -f \
		'{{with .Module}}{{if and (not .Main) .Version (ne .Path "github.com/cloudfield-ai/cloudfield/wire")}}{{.Path}}@{{.Version}} {{.Dir}}{{end}}{{end}}' \
		$packages >> "$work/modules"
done
sort -u "$work/modules" > "$work/sorted"
{
	printf 'Go runtime and standard library (%s)\n\n' "$(go env GOVERSION)"
	cat "$(go env GOROOT)/LICENSE"
	while read -r module dir; do
		[ -n "$module" ] || continue
		test -d "$dir"
		printf '\n--- %s ---\n' "$module"
		found=no
		for file in "$dir"/[Ll][Ii][Cc][Ee][Nn][SsCc][Ee]* "$dir"/[Cc][Oo][Pp][Yy][Ii][Nn][Gg]* "$dir"/[Nn][Oo][Tt][Ii][Cc][Ee]*; do
			[ -f "$file" ] && [ ! -L "$file" ] || continue
			printf '\n%s\n' "${file##*/}"
			cat "$file"
			found=yes
		done
		if [ "$found" = no ]; then echo "Check license manually: $module" >&2; fi
	done < "$work/sorted"
} > "$out"
