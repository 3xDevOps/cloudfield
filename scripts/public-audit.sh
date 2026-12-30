#!/bin/sh
set -eu

old_brand="$(printf 'Ica%s' 'rus')"
old_brand_lower="$(printf 'ica%s' 'rus')"
old_server="$(printf 'ica%s-server' 'rus')"
old_cli_path="$(printf 'cmd/%s' "$old_brand_lower")"
old_server_path="$(printf 'cmd/%s' "$old_server")"
old_unit_path="$(printf '%s.service' "$old_server")"
old_module="github.com/cloudfield-ai/${old_brand}"
old_operator="$(printf 'ica%s-operator' 'rus')"
plan_dir_name="$(printf 'super%s' 'powers')"
private_plan_dir="$(printf '%s/%s' 'docs' "$plan_dir_name")"
linear_host="$(printf '%s.%s/%s' 'linear' 'app' 'supersuccessfulstartup')"
private_path_one="$(printf '%s/%s' '/home' 'varram')"
private_path_two="$(printf '%s/%s' '/home' 'huang')"
issue_prefix="$(printf 'SU%s' 'P-')"
provider_prefix="$(printf '%s%s' 'sk-' 'ant-')"
provider_pattern="$(printf '%s%s' 'api' '03-')"
invite="$(printf '%s%s' '7f3c1a9e0b2d4f6a8c5e1b7d9a0f' '2c4e')"
failed=0

check_fixed() {
	needle=$1
	if matches=$(git grep --untracked -n -I -F -- "$needle" -- . ':(exclude)scripts/public-audit.sh'); then
		printf '%s\n' "$matches"
		failed=1
	fi
}

check_regex() {
	pattern=$1
	if matches=$(git grep --untracked -n -I -E -- "$pattern" -- . ':(exclude)scripts/public-audit.sh'); then
		printf '%s\n' "$matches"
		failed=1
	fi
}

check_fixed "$old_brand"
check_fixed "$old_brand_lower"
check_fixed "$old_server"
check_fixed "$old_module"
check_fixed "$old_operator"
check_fixed "$linear_host"
check_fixed "$plan_dir_name"
check_fixed "$private_path_one"
check_fixed "$private_path_two"
check_fixed '$25'
check_fixed '$150'
check_fixed '$20k'
check_fixed "$provider_prefix"
check_fixed "$provider_pattern"
check_fixed "$invite"
check_regex "${issue_prefix}[0-9]+"

legacy_path_pattern="(^|/)${private_plan_dir}(/|$)|(^|/)${old_cli_path}(/|$)|(^|/)${old_server_path}(/|$)|(^|/)${old_unit_path}$|(^|/)cloudfield\\.db(-wal|-shm)?$|(^|/)cloudfield-data/"
if paths=$(git ls-files --cached --others --exclude-standard | grep -E "$legacy_path_pattern"); then
	printf '%s\n' "$paths"
	failed=1
fi

# The legal operator and the two existing GitHub signing secrets retain their names.
operator='Aether Cloud Inc.'
brand=${operator%% *}
matches=$(git grep --untracked -niI -F "$brand" -- . |
    awk -v brand="$brand" -v operator="$operator" '{
        line = $0
        if (line ~ /^(scripts\/install(-test)?[.]sh|internal\/selfupdate\/links[.]go):/ ) sub(tolower(brand), "", line)
        while (i = index(line, operator))
            line = substr(line, 1, i - 1) " " substr(line, i + length(operator))
        if (line ~ /^\.github\/workflows\/(release-build|nightly|promote|release)\.yml:[0-9]+:/) {
            key = toupper(brand) "_(NIGHTLY|RELEASE)_SIGNING_KEY"
            sub(":[0-9]+: +" key ":", ":", line)
            gsub("secrets[.]" key "([^A-Za-z0-9_]|$)", " ", line)
        }
        if (index(tolower(line), tolower(brand))) print
    }')
if [ -n "$matches" ]; then
	printf '%s\n' "$matches"
	failed=1
fi
if paths=$(git ls-files --cached --others --exclude-standard | grep -iF "$brand"); then
	printf '%s\n' "$paths"
	failed=1
fi

python3 scripts/audit-user-docs.py || failed=1

# The product embeds every top-level Markdown file in docs/.
unlisted=$(find docs -name '*.md' ! -path docs/README.md | while IFS= read -r page; do
	name=${page#docs/}
	if ! grep -Fq -e "]($name)" -e "]($name#" -e "](./$name)" -e "](./$name#" docs/README.md; then
		printf '%s\n' "$page"
	fi
done)
if [ -n "$unlisted" ]; then
	printf 'Link these guides from docs/README.md or move contributor notes to engineering/.\n%s\n' "$unlisted"
	failed=1
fi

if [ "$failed" -ne 0 ]; then
	echo 'public audit: FAIL' >&2
	exit 1
fi

echo 'public audit: PASS'
