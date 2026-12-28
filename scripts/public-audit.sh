#!/bin/sh
set -eu

old_brand="$(printf 'Ica%s' 'rus')"
old_brand_lower="$(printf 'ica%s' 'rus')"
old_server="$(printf 'ica%s-server' 'rus')"
old_cli_path="$(printf 'cmd/%s' "$old_brand_lower")"
old_server_path="$(printf 'cmd/%s' "$old_server")"
old_unit_path="$(printf '%s.service' "$old_server")"
old_module="github.com/3xDevOps/${old_brand}"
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

# The product is named Cloudfield. Each line below excuses one name that is
# still Cloudfield in one file, and its note says what reads it. stays excuses
# only its phrase, never another Cloudfield on the same line; stays_line
# excuses one whole line exactly as written. Both take EREs.
stays_names=''
stays() {
	stays_names="$stays_names
\\%^$1:[0-9]+:% s%$2%@%g"
}
stays_line() {
	stays_names="$stays_names
\\%^$1:[0-9]+:$2\$%d"
}

stays 'web/src/store/session-rows\.ts' '/\^\(\?:Cloudfield\|Cloudfield\) has' # the dashboard: wake prompts in older sessions' history
stays 'web/src/index\.css' "'Cloudfield Symbols'" # browsers: the bundled symbol font's family
stays 'web/src/index\.css' "'Cloudfield Nerd Symbols'" # browsers: the bundled Nerd symbol font's family
stays '(docs/[^:]*|user-docs/[^:]*|README\.md|android/listing/[^:]*|packaging/[^:]*|internal/edge/service/templates/[^:]*)' 'Aether Cloud Inc\.' # the service operator's legal name
stays 'docs/edge\.md' "[\`']Cloudfield-Edge-Version" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Cloudfield-Edge-Browser" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Cloudfield-Edge-Relay-Origin" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Cloudfield-Edge-Retiring" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Cloudfield-Edge-Regional-Relay" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Cloudfield-Edge-Regional-Pass" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/install\.md' 'Programs\\Cloudfield' # Windows: the CLI's install directory
stays 'docs/install\.md' 'Cloudfield\.app' # people removing the old macOS app
stays 'docs/install\.md' 'Cloudfield\.lnk' # people removing the old Start Menu entry
stays 'docs/install\.md' 'Cloudfield Desktop' # people removing the old Windows app folder
stays 'docs/install\.md' 'app was named Cloudfield' # people looking for the old app
stays 'docs/install\.md' 'next start removes Cloudfield\.' # people looking for the old app
stays 'docs/install\.md' 'Cloudfield beside Cloudfield' # people looking for the old app

stays 'internal/edge/proto/api\.go' '"Cloudfield-Edge-Version"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Cloudfield-Edge-Client-Addr"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Cloudfield-Edge-Relay-Origin"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Cloudfield-Edge-Regional-Relay"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Cloudfield-Edge-Regional-Pass"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/connector\.go' '"Cloudfield-Edge-Browser"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/notice\.go' '"Cloudfield-Edge-Retiring"' # edges and servers: an edge header, rename plan "What stays"
stays 'scripts/edge-update\.sh' "'Cloudfield-Edge-Version: 1'" # the relay it asks: an edge header
stays 'images/browser/server\.mjs' "'X-Cloudfield-Metadata'" # the server's browser client reads this header
stays 'internal/browser/client\.go' '"X-Cloudfield-Metadata"' # read from the browser image's server.mjs
stays 'internal/webgate/history\.go' '"X-Cloudfield-Truncated-Before"' # HTTP clients of the history download
stays 'internal/cli/dial\.go' '"SSH-2\.0-Cloudfield "' # servers of every version: the client's SSH banner
stays 'internal/sshd/clientgate\.go' '"SSH-2\.0-Cloudfield "' # sshd: the banner of clients of every version
stays 'internal/github/github\.go' '"User-Agent", "Cloudfield"' # GitHub's servers, and nothing else
stays 'cmd/cloudfield/gui_build\.go' 'Programs\\Cloudfield' # Windows: the CLI's install directory
stays 'internal/localops/desktop\.go' '"Programs", "Cloudfield"' # Windows: the CLI's install directory
stays 'desktop/main\.js' "'Programs', 'Cloudfield'" # Windows: the CLI's install directory
stays 'scripts/install\.ps1' 'Programs\\Cloudfield' # Windows: the CLI's install directory
stays 'scripts/install\.ps1' "@\\('Cloudfield', 'Cloudfield' " # the installer: removes the old desktop app's folder
stays_line 'internal/localops/desktop\.go' 'const legacyProductName = "Cloudfield"' # gui: finds, stops and removes the old desktop app
stays 'internal/localops/desktop\.go' '"StartupWMClass=Cloudfield\\n"' # the window manager: the app's window class
stays 'android/app/src/main/AndroidManifest\.xml' 'Theme\.Cloudfield' # the Android build: a resource identifier
stays 'android/app/src/main/res/values/themes\.xml' 'Theme\.Cloudfield' # the Android build: a resource identifier
stays 'android/app/src/main/res/values-night/themes\.xml' 'Theme\.Cloudfield' # the Android build: a resource identifier

# The server compares the installed unit and slice with unit.go byte for
# byte (warnIfUnitOutdated, fileOutdated), and tests pin the packaged files
# to it; the rename plan's "Server unit" keeps that text on every host.
stays_line 'internal/serversetup/unit\.go' 'Description=Cloudfield agent development server' # the server, against the installed unit
stays_line 'packaging/systemd/cloudfield-server\.service' 'Description=Cloudfield agent development server' # the server, against the installed unit
stays_line 'internal/serversetup/unit\.go' 'Description=Cloudfield session containers' # the server, against the installed slice
stays_line 'packaging/systemd/cloudfield\.slice' 'Description=Cloudfield session containers' # the server, against the installed slice
stays_line 'internal/serversetup/unit\.go' 'Documentation=https://github\.com/3xDevOps/Cloudfield/blob/main/docs/install\.md' # the server, against both installed files
stays_line 'packaging/systemd/cloudfield-server\.service' 'Documentation=https://github\.com/3xDevOps/Cloudfield/blob/main/docs/install\.md' # the server, against the installed unit
stays_line 'packaging/systemd/cloudfield\.slice' 'Documentation=https://github\.com/3xDevOps/Cloudfield/blob/main/docs/install\.md' # the server, against the installed slice

# Hints that still tell a person to type cloudfield or cloudfield-server. Each
# group is one reason the old spelling must stay, from the pull requests
# that moved the hints to cloudfield (#1531 to #1588, "What stays").
# The argument is or can be an cloudfield:// link:
stays '(internal/edge/proto/refused\.go|docs/(edge|teams)\.md)' 'or run: cloudfield link <link>' # a Windows user: cmd.exe splits an cloudfield:// link through cloudfield.cmd
stays 'web/src/routes/(members/sign-ins|onboarding/sign-in)\.tsx' 'cloudfield link (&apos;|--claim \$|\$)' # a Windows user: cmd.exe splits an cloudfield:// link through cloudfield.cmd
stays 'docs/(agents|teams)\.md' 'cloudfield link`? on Windows' # a Windows user: cmd.exe splits an cloudfield:// link through cloudfield.cmd
stays 'docs/edge\.md' 'run `cloudfield link <link>`' # a Windows user: cmd.exe splits an cloudfield:// link through cloudfield.cmd
stays 'engineering/dashboard-frontend\.md' 'the `cloudfield link` command to copy' # a Windows user: the dashboard's command, see sign-in.tsx
stays 'engineering/dashboard-frontend\.md' 'signed in as that account, or `cloudfield$' # a Windows user: the dashboard's link command, see sign-ins.tsx
# Shown only on Windows:
stays 'docs/install\.md' '(Then it runs `cloudfield gui build`, which installs|only if you ran `cloudfield gui build --source`)' # Windows: install.ps1 and the Windows removal steps
# Run on another machine, whose install may have no cloudfield name yet:
stays 'internal/edge/service/pages\.go' 'cloudfield login --edge \%s or cloudfield login --edge \%s"' # an edge page, read beside a client the edge cannot see, which may predate cloudfield (v0.8.7-beta.15)
stays 'internal/edge/proto/refused\.go' '(\\n  |")sudo cloudfield-server device (approve |review")' # the refusal of a server older than this client, whose host may predate cloudfield-server
stays 'docs/edge\.md' '(  sudo cloudfield-server device review|approval code for `sudo cloudfield-server device)$' # people comparing the edge's refusal in refused.go
# A server known only over the wire, which may predate cloudfield-server (v0.8.7):
stays 'internal/cli/update\.go' 'sudo cloudfield-server update' # a person at a client whose server host may lack the cloudfield-server link
stays '(cmd/cloudfield/(link|servers)|internal/cli/edgepath)\.go' 'cloudfield-server edge status' # an admin at that server's host
stays 'web/src/routes/settings/notifications\.tsx' 'sudo cloudfield-server slack setup' # an admin at that server's host
stays 'web/src/(components/(connection-error|shell/connection)|routes/(settings/connectors|onboarding/servers))\.tsx' 'cloudfield-server edge (status|claim-code)' # an admin at that server's host
stays 'engineering/dashboard-frontend\.md' 'and shows `sudo cloudfield-server$' # an admin at that server's host: the dashboard's command, see connection-error.tsx
stays 'engineering/dashboard-frontend\.md' 'over `sudo cloudfield-server edge status`' # an admin at that server's host: the dashboard's command, see servers.tsx
stays '(internal/edge/(relay/http|service/universal)\.go|web/src/routes/settings/connectors\.tsx)' 'cloudfield-server update' # an admin whose server is too old for connectors or this edge address
stays 'docs/(connectors|edge|edge-retire)\.md' '(an admin first runs `sudo cloudfield-server update`|upgrade it: sudo cloudfield-server update`|runs sudo cloudfield-server update`|cloudfield-server update`, `403 this server|   sudo cloudfield-server update$)' # an admin whose server is too old for connectors or this edge address
stays 'docs/edge-retire\.md' '`cloudfield-server install` writes' # an admin whose server is too old for this edge address
# The binary's directory is not writable, or the server has no root unit:
stays '(cmd/cloudfield/update\.go|cmd/cloudfield-server/update\.go|internal/(localgw/update|serverupdate/serverupdate)\.go|web/src/(components/(cli-)?update-banner\.tsx|lib/types\.ts|store/updates\.ts)|docs/(install|local-gateway|security|edge-retire)\.md|engineering/dashboard-frontend\.md)' '(sudo )?cloudfield update' # a person where no cloudfield runs the CLI, or it could not be probed; sudo resets HOME
stays 'docs/local-gateway\.md' 'rename between its steps\. `sudo cloudfield$' # a person where the CLI could not make its cloudfield name; sudo resets HOME
# Inside a session or sandbox, where only /opt/cloudfield/cloudfield-server exists:
stays 'cmd/cloudfield-server/main\.go' 'usage: cloudfield-server package-exchange' # agents and people in a session
stays 'cmd/cloudfield-server/report\.go' 'cloudfield-server report' # agents and people in a session
stays 'internal/codexapp/launch\.go' 'usage: cloudfield-server codex-app-server' # a session terminal
stays 'internal/dictation/engine_linux\.go' 'usage: cloudfield-server dictation engine' # the dictation container's stderr
stays 'docs/mcp-bridge\.md' '`cloudfield-server mcp --assistant`' # the member assistant's sandbox
# An old client with no cloudfield name reads protocol.UpdateCommand:
stays 'internal/protocol/protocol\.go' 'UpdateCommand = "cloudfield update"' # a client older than the server
stays '(CONTRIBUTING|docs/install)\.md' 'update this client first: run `cloudfield update`' # people comparing the -32005 refusal
stays '(CONTRIBUTING|docs/install)\.md' '`cloudfield update` if `cloudfield` is not found|told `cloudfield update`' # people comparing the -32005 refusal of a client with only cloudfield
stays 'docs/local-gateway\.md' '"command":"cloudfield update"' # people comparing the 426 body
# What an older build prints:
stays 'docs/edge-retire\.md' '(cloudfield-server: usage: cloudfield-server edge|adds `to move back:` with `sudo cloudfield-server edge move$|older than this one prints `cloudfield mcp`)' # a reader on that older build
stays 'docs/connectors\.md' '`cloudfield mcp` is the same command under' # a reader with an older CLI
stays 'docs/agents\.md' '`cloudfield help agents` if `cloudfield` is not found' # an agent on a host without the cloudfield name
# Program, process, file and unit names, not commands to type:
stays 'cmd/cloudfield/register\.go' '"cloudfield server update"' # namesServerUpdate: errors from servers before the rename
stays 'internal/cli/runssh\.go' '"# Written by `cloudfield ssh-config`\.' # AcceptNewRunHosts: the header of the cloudfield_config v0.10.0 and earlier wrote
stays 'internal/serversetup/unit\.go' '"cloudfield-server (config set <key> <value>|setup)"' # the server, against the installed unit byte for byte
stays 'cmd/cloudfield-server/update\.go' 'ExecStart does not run `cloudfield-server serve`' # a person reading the unit's ExecStart
stays 'docs/(failure-handling|install)\.md' "'cloudfield-server serve'" # pgrep: the process's command line
stays 'docs/failure-handling\.md' '`cloudfield-server (serve|mcp)` process' # a person finding the process
stays 'engineering/testing\.md' 'staged `cloudfield-server mcp` bridge' # people reading the soak test: the staged binary
stays '\.agents/skills/verify-cloudfield/SKILL\.md' 'runs `cloudfield(-server serve --data-dir <run>/data| gui --json --port 0)' # agents reading what the e2e harness runs: dist/cloudfield-server and dist/cloudfield by path
stays '[^:]*' 'git (-C [^ ]+ )?(remote [a-z-]+|push|fetch|pull)( -[^ ]+)* cloudfield ' # git: the remote is named cloudfield in every linked checkout
# A program's name before its version:
stays '(internal/edge/relay/http\.go|docs/(connectors|edge)\.md)' 'runs cloudfield-server (\%s|<version>), which (has no MCP endpoint|does not serve the connector)' # a person reading the edge's refusal: the version that server runs

# The name Cloudfield stands alone when no letter, digit or underscore touches
# it, when underscores that touch it lead to the line's edge or another
# character (Markdown's _Cloudfield_), or when a string escape such as \n,
# \x1b, —, \033 or PowerShell's `n comes right before it. An identifier
# such as CloudfieldDesktop or X_Cloudfield_Y is not the name.
old_name='((^|[^A-Za-z0-9_])_*|(\\|`)[A-Za-z]|\\(x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|[0-7]{1,3}))Cloudfield_*([^A-Za-z0-9_]|$)'
# Prints each git grep line on stdin whose text still matches the ERE $1
# once every excepted name in its file is replaced by @.
old_name_left() {
	sed -n -E -e h -e "$stays_names" -e 's/^[^:]*:[0-9]+://' -e "\\%$1%!d" -e g -e p
}

check_old_name() {
	matches=$(git grep --untracked -n -I -e Cloudfield -- "$@" | old_name_left "$old_name")
	if [ -n "$matches" ]; then
		printf '%s\n' "$matches"
		failed=1
	fi
}

check_old_name 'internal/edge/service/templates' 'packaging/claude-connector' \
	'packaging/chatgpt-plugin' 'android/listing' 'docs' 'engineering' ':(exclude)engineering/plans'
# Comment lines in dashboard source are not copy.
if matches=$(check_old_name 'web/src' 'web/public/sw.js' ':(exclude)web/src/test' \
	':(exclude)web/src/*.test.ts' ':(exclude)web/src/*.test.tsx' |
	grep -v -E '^[^:]+:[0-9]+:[[:space:]]*(//|/\*|\*([[:space:]]|/|$))'); then
	printf '%s\n' "$matches"
	failed=1
fi

# Strings in Go, the desktop and Android apps, scripts, images and unit
# files, and the root guides. Tests, smoke checks and the mocks, fakes and
# helpers only tests build hold fixtures of old installs. A comment line is
# not copy, and only a file whose language starts a comment with that
# marker drops it: Markdown keeps every line but <!--. A line inside a
# string that starts with its language's marker still passes, such as //
# in a Go raw string or # in a shell heredoc.
matches=$(git grep --untracked -n -I -e Cloudfield -- \
	'cmd' 'internal' 'desktop' 'android/app/src/main' 'scripts' 'images' \
	'packaging/systemd' 'web/dev-server.mjs' 'Makefile' '*.md' \
	':(exclude)docs' ':(exclude)engineering' ':(exclude)research' ':(exclude)android/listing' \
	':(exclude)*_test.go' ':(exclude)*.test.js' ':(exclude)*.test.mjs' \
	':(exclude)*_test.mjs' ':(exclude)*-test.sh' ':(exclude)*-test.ps1' \
	':(exclude)scripts/*-smoke.*' ':(exclude)scripts/update-smoke-app.cjs' \
	':(exclude)images/browser/smoke.mjs' ':(exclude)images/smoke' \
	':(exclude)*/testdata/*' ':(exclude)internal/selfupdate/releasetest' \
	':(exclude)internal/acphost/acpmock' ':(exclude)internal/codexapp/codexmock' \
	':(exclude)internal/assistant/eval/fake.go' ':(exclude)internal/sessioneval/fake.go' \
	':(exclude)internal/store/storetest' ':(exclude)internal/edge/edgetest' \
	':(exclude)internal/testhome' ':(exclude)scripts/public-audit.sh' |
	grep -v -E \
		-e '^[^:]+\.(go|js|mjs|cjs|ts|kt):[0-9]+:[[:space:]]*(//|/\*|\*([[:space:]]|/|$))' \
		-e '^([^:]*/)?(Makefile|Dockerfile|Dockerfile\.dockerignore|config-x86_64|[^:/]+\.(sh|ps1|py|ya?ml|service|slice|timer)):[0-9]+:[[:space:]]*#' \
		-e '^[^:]+\.(xml|html|md):[0-9]+:[[:space:]]*<!--' |
	old_name_left "$old_name")
if [ -n "$matches" ]; then
	printf '%s\n' "$matches"
	failed=1
fi

# A hint that tells a person to type cloudfield or cloudfield-server and one of its
# commands, a <placeholder> or a format verb says cloudfield or
# cloudfield-server; so does a code span, sudo, run, runs, with, type or a
# colon that ends a line with the old name, as a hard-wrapped hint does.
# The commands are the client's register calls, every name on a case line
# of the server's dispatch switch, and help. The boundary is the old
# name's, and a /, . or - before it makes a path, host or file name. % is
# escaped for old_name_left's sed.
registered=$(git grep --untracked -h -A1 'register(command{' -- 'cmd/cloudfield/*.go' ':(exclude)*_test.go')
client_commands=$(printf '%s\n' "$registered" |
	sed -n -E 's/^[[:space:]]*name:[[:space:]]*"([^"]+)",$/\1|/p' | tr -d '\n')
if [ "$(printf '%s\n' "$registered" | grep -c 'register(command{')" -ne \
	"$(($(printf '%s' "$client_commands" | tr -cd '|' | wc -c)))" ]; then
	echo 'public audit: each register(command{ in cmd/cloudfield needs its name: "<command>", on the next line' >&2
	failed=1
fi
server_commands=$(sed -n -E '/^[[:space:]]case "/{s/^[[:space:]]case (.*):.*/\1/;s/"([^"]+)"(, )?/\1|/g;p;}' cmd/cloudfield-server/main.go | tr -d '\n')
command_end='([^A-Za-z0-9_-]|$)|<[a-z]|\%[sqv]|\%\[[0-9]+\][sqv]'
typed_hint='((^|[^A-Za-z0-9_./-])_*|(\\|`)[A-Za-z]|\\(x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|[0-7]{1,3}))(cloudfield +(('"$client_commands"'help)'"$command_end"')|cloudfield-server +(('"$server_commands"'help)'"$command_end"'))|(`|sudo )cloudfield(-server)? *$|((^|[^A-Za-z0-9_])(runs?|with|type)|:) cloudfield(-server)? *$'
matches=$(git grep --untracked -n -I -e cloudfield -- \
	'cmd/*.go' 'internal/*.go' 'web/src' 'desktop/*.js' 'android/app/src/main' \
	'scripts/*.sh' 'scripts/*.ps1' '*.md' ':(exclude)engineering/plans' ':(exclude)research' \
	':(exclude)*_test.go' ':(exclude)*.test.*' ':(exclude)web/src/test' \
	':(exclude)*-test.sh' ':(exclude)*-test.ps1' ':(exclude)scripts/*-smoke.*' \
	':(exclude)*/testdata/*' ':(exclude)internal/selfupdate/releasetest' \
	':(exclude)internal/acphost/acpmock' ':(exclude)internal/codexapp/codexmock' \
	':(exclude)internal/assistant/eval/fake.go' ':(exclude)internal/sessioneval/fake.go' \
	':(exclude)internal/store/storetest' ':(exclude)internal/edge/edgetest' \
	':(exclude)internal/testhome' ':(exclude)scripts/public-audit.sh' |
	grep -v -E \
		-e '^[^:]+\.(go|js|ts|tsx|kt):[0-9]+:[[:space:]]*(//|/\*|\*([[:space:]]|/|$))' \
		-e '^[^:]+\.(sh|ps1):[0-9]+:[[:space:]]*#' \
		-e '^[^:]+\.(xml|md):[0-9]+:[[:space:]]*<!--' |
	old_name_left "$typed_hint")
if [ -n "$matches" ]; then
	printf '%s\n' "$matches"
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
