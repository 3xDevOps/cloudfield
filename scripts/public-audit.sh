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

legacy_path_pattern="(^|/)${private_plan_dir}(/|$)|(^|/)${old_cli_path}(/|$)|(^|/)${old_server_path}(/|$)|(^|/)${old_unit_path}$|(^|/)aether\\.db(-wal|-shm)?$|(^|/)aether-data/"
if paths=$(git ls-files --cached --others --exclude-standard | grep -E "$legacy_path_pattern"); then
	printf '%s\n' "$paths"
	failed=1
fi

# The product is named Cloudfield. Each line below excuses one name that is
# still Aether in one file, and its note says what reads it. stays excuses
# only its phrase, never another Aether on the same line; stays_line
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

stays 'web/src/store/session-rows\.ts' '/\^\(\?:Aether\|Cloudfield\) has' # the dashboard: wake prompts in older sessions' history
stays 'web/src/index\.css' "'Aether Symbols'" # browsers: the bundled symbol font's family
stays 'web/src/index\.css' "'Aether Nerd Symbols'" # browsers: the bundled Nerd symbol font's family
stays 'docs/styles\.md' '`Aether Symbols`' # people matching index.css: the font family
stays 'docs/styles\.md' '`Aether Nerd Symbols`' # people matching index.css: the font family
stays 'android/listing/README\.md' 'The Aether mark and wordmark' # listing editors: the feature graphic still shows it
stays 'android/listing/README\.md' 'The Aether board on a phone' # listing editors: screenshot 1 is not shot again
stays 'docs/edge\.md' "[\`']Aether-Edge-Version" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Browser" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Relay-Origin" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Retiring" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Regional-Relay" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/edge\.md' "[\`']Aether-Edge-Regional-Pass" # edges and servers: an edge header, rename plan "What stays"
stays 'docs/install\.md' 'Programs\\Aether' # Windows: the CLI's install directory
stays 'docs/install\.md' 'Aether\.app' # people removing the old macOS app
stays 'docs/install\.md' 'Aether\.lnk' # people removing the old Start Menu entry
stays 'docs/install\.md' 'Aether Desktop' # people removing the old Windows app folder
stays 'docs/install\.md' 'app was named Aether' # people looking for the old app
stays 'docs/install\.md' 'next start removes Aether\.' # people looking for the old app
stays 'docs/install\.md' 'Aether beside Cloudfield' # people looking for the old app

stays 'internal/edge/proto/api\.go' '"Aether-Edge-Version"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Aether-Edge-Client-Addr"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Aether-Edge-Relay-Origin"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Aether-Edge-Regional-Relay"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/api\.go' '"Aether-Edge-Regional-Pass"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/connector\.go' '"Aether-Edge-Browser"' # edges and servers: an edge header, rename plan "What stays"
stays 'internal/edge/proto/notice\.go' '"Aether-Edge-Retiring"' # edges and servers: an edge header, rename plan "What stays"
stays 'scripts/edge-update\.sh' "'Aether-Edge-Version: 1'" # the relay it asks: an edge header
stays 'images/browser/server\.mjs' "'X-Aether-Metadata'" # the server's browser client reads this header
stays 'internal/browser/client\.go' '"X-Aether-Metadata"' # read from the browser image's server.mjs
stays 'internal/webgate/history\.go' '"X-Aether-Truncated-Before"' # HTTP clients of the history download
stays 'internal/cli/dial\.go' '"SSH-2\.0-Aether "' # servers of every version: the client's SSH banner
stays 'internal/sshd/clientgate\.go' '"SSH-2\.0-Aether "' # sshd: the banner of clients of every version
stays 'internal/github/github\.go' '"User-Agent", "Aether"' # GitHub's servers, and nothing else
stays 'cmd/aether/gui_build\.go' 'Programs\\Aether' # Windows: the CLI's install directory
stays 'internal/localops/desktop\.go' '"Programs", "Aether"' # Windows: the CLI's install directory
stays 'desktop/main\.js' "'Programs', 'Aether'" # Windows: the CLI's install directory
stays 'scripts/install\.ps1' 'Programs\\Aether' # Windows: the CLI's install directory
stays 'scripts/install\.ps1' "@\\('Aether', 'Cloudfield' " # the installer: removes the old desktop app's folder
stays_line 'internal/localops/desktop\.go' 'const legacyProductName = "Aether"' # gui: finds, stops and removes the old desktop app
stays 'internal/localops/desktop\.go' '"StartupWMClass=Aether\\n"' # the window manager: the app's window class
stays 'internal/coordhooks/omp\.ts' "[\`']Aether mailbox: " # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/pi\.ts' "[\`']Aether mailbox: " # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/opencode-v1\.js' "Error\\('Aether: do not co-load" # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/opencode-v1\.js' "Error\\('Aether mailbox wake was cancelled" # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/opencode-v2\.js' "Error\\('Aether: do not co-load" # every server version: a byte-pinned copy in member homes
stays 'internal/coordhooks/opencode-v2\.js' "Error\\('Aether mailbox wake was cancelled" # every server version: a byte-pinned copy in member homes
stays 'android/app/src/main/AndroidManifest\.xml' 'Theme\.Aether' # the Android build: a resource identifier
stays 'android/app/src/main/res/values/themes\.xml' 'Theme\.Aether' # the Android build: a resource identifier
stays 'android/app/src/main/res/values-night/themes\.xml' 'Theme\.Aether' # the Android build: a resource identifier
stays 'scripts/make-icons\.py' 'from the Aether mark and wordmark' # people: true until the Play graphic is replaced
stays 'scripts/make-icons\.py' 'still shows the Aether name' # people: true until the Play graphic is replaced
stays 'CONTRIBUTING\.md' 'graphic still shows the Aether mark and name' # people: true until the Play graphic is replaced

# The server compares the installed unit and slice with unit.go byte for
# byte (warnIfUnitOutdated, fileOutdated), and tests pin the packaged files
# to it; the rename plan's "Server unit" keeps that text on every host.
stays_line 'internal/serversetup/unit\.go' 'Description=Aether agent development server' # the server, against the installed unit
stays_line 'packaging/systemd/aether-server\.service' 'Description=Aether agent development server' # the server, against the installed unit
stays_line 'internal/serversetup/unit\.go' 'Description=Aether session containers' # the server, against the installed slice
stays_line 'packaging/systemd/aether\.slice' 'Description=Aether session containers' # the server, against the installed slice
stays_line 'internal/serversetup/unit\.go' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/install\.md' # the server, against both installed files
stays_line 'packaging/systemd/aether-server\.service' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/install\.md' # the server, against the installed unit
stays_line 'packaging/systemd/aether\.slice' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/install\.md' # the server, against the installed slice
# Left on 2026-12-03 for the edge's owner to change with an edge release.
stays_line 'packaging/systemd/aether-edge\.service' 'Description=Aether edge \(sign-in service and relay\)' # systemctl on edge hosts: edge owner, #1421
stays_line 'packaging/systemd/aether-edge-update\.service' 'Description=Aether edge automatic update' # systemctl on edge hosts: edge owner, #1421
stays_line 'packaging/systemd/aether-edge-update\.timer' 'Description=Aether edge automatic update window' # systemctl on edge hosts: edge owner, #1421
stays_line 'packaging/systemd/aether-edge-update-recover\.service' 'Description=Aether edge: finish an update a reboot interrupted' # systemctl on edge hosts: edge owner, #1421
stays_line 'images/edge/Dockerfile' '[[:space:]]+org\.opencontainers\.image\.description="Aether edge: GitHub sign-in and relay for Aether servers" \\' # docker inspect: edge owner, #1421
# GitHub redirects these; the rename plan's "Phase 4: the repositories"
# keeps them under 3xDevOps/Aether.
stays_line 'packaging/systemd/aether-edge\.service' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/edge\.md' # systemctl, then GitHub's redirect
stays_line 'packaging/systemd/aether-edge-update\.service' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/edge\.md#automatic-updates' # systemctl, then GitHub's redirect
stays_line 'packaging/systemd/aether-edge-update\.timer' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/edge\.md#automatic-updates' # systemctl, then GitHub's redirect
stays_line 'packaging/systemd/aether-edge-update-recover\.service' 'Documentation=https://github\.com/3xDevOps/Aether/blob/main/docs/edge\.md#automatic-updates' # systemctl, then GitHub's redirect
stays_line 'images/edge/Dockerfile' '[[:space:]]+org\.opencontainers\.image\.source="https://github\.com/3xDevOps/Aether" \\' # registries, then GitHub's redirect

# Hints that still tell a person to type aether or aether-server. Each
# group is one reason the old spelling must stay, from the pull requests
# that moved the hints to cloudfield (#1531 to #1588, "What stays").
# The argument is or can be an aether:// link:
stays 'cmd/aether/link\.go' 'aether link (<join link>|--claim)' # a Windows user: cmd.exe splits an aether:// link through cloudfield.cmd
stays 'cmd/aether/(servers|status)\.go' 'aether link --claim <code>' # a Windows user: cmd.exe splits an aether:// link through cloudfield.cmd
stays '(internal/cli/config\.go|docs/terminal\.md)' 'then aether link --claim <code>' # a Windows user: cmd.exe splits an aether://claim link through cloudfield.cmd
stays '(internal/edge/proto/refused\.go|docs/(edge|teams)\.md)' 'or run: aether link <link>' # a Windows user: cmd.exe splits an aether:// link through cloudfield.cmd
stays 'internal/syncd/syncd\.go' 'run aether link once' # a Windows user: cmd.exe splits an aether:// link through cloudfield.cmd
stays 'web/src/routes/(members/sign-ins|onboarding/connect-step|onboarding/edge-link)\.tsx' 'aether link (&apos;|--claim \$|\$)' # a Windows user: cmd.exe splits an aether:// link through cloudfield.cmd
stays 'docs/(agents|teams)\.md' 'aether link`? on Windows' # a Windows user: cmd.exe splits an aether:// link through cloudfield.cmd
stays 'docs/edge\.md' 'run `aether link <link>`' # a Windows user: cmd.exe splits an aether:// link through cloudfield.cmd
stays 'docs/dashboard-frontend\.md' 'the `aether link` command to copy' # a Windows user: the dashboard's command, see edge-link.tsx
stays 'docs/dashboard-frontend\.md' 'signed in as that account, or `aether$' # a Windows user: the dashboard's link command, see sign-ins.tsx
# The command replays text the person typed, which cmd.exe expands or splits:
stays 'docs/failure-handling\.md' 'aether session --agent <agent> --mode <mode> --workspace' # a person pasting the retry cmd/aether/run.go prints with their task in it
# Shown only on Windows:
stays 'cmd/aether/gui_build\.go' 'aether gui build --source builds the app' # Windows: only Windows downloads the prebuilt app
stays 'cmd/aether/init\.go' 'aether init prepares a Linux server' # Windows: the runtime.GOOS == "windows" branch
stays '(internal/localgw/rebuild\.go|docs/local-gateway\.md)' 'run `aether gui build`, or reinstall' # Windows: the shell too old to update itself
stays 'internal/selfupdate/update\.go' 're-run `aether update` from an elevated terminal' # Windows: the elevated-terminal branch
stays 'docs/local-gateway\.md' 'On Windows the banner shows `aether update`' # Windows: the banner's Windows line
stays 'web/src/components/cli-update-banner\.tsx' "windows \\? 'aether update'" # Windows: the banner's Windows line
stays 'scripts/install\.ps1' 'aether (gui build|link|login)' # Windows: install.ps1 runs only there
stays 'docs/install\.md' '(Then it runs `aether gui build`, which installs|only if you ran `aether gui build --source`)' # Windows: install.ps1 and the Windows removal steps
# Run on another machine, whose install may have no cloudfield name yet:
stays 'cmd/aether-server/install\.go' '"aether (login|link|mcp)' # a person at a computer that has not connected yet; link also takes aether:// links
stays 'cmd/aether/init\.go' 'aether link <host>:2222' # a person at a client that has not connected yet
stays 'internal/sshd/server\.go' '(on this machine run `aether login\%\[1\]s`, then `aether link --claim <code>\%\[1\]s`|in another terminal `aether link 127\.0\.0\.1:\%\[2\]s`)' # the first-admin banner, before any client gate; --claim also takes aether:// links
stays 'internal/sshd/connector\.go' '(a code from aether mcp|binds it with aether member link --reviewer|role with aether member role)' # a browser on the connector consent page, for another computer
stays 'internal/edge/proto/refused\.go' '(\\n|")  (aether device (approve \%s|list)|sudo aether-server device (approve \%s|review))(\\n|")' # the edge's refusal banner: nothing gates client or server version
stays 'internal/edge/service/account\.go' '"aether member transfer' # an edge page: the edge gates no version
stays 'internal/edge/service/pages\.go' 'run aether login again' # an edge page: the edge gates no version
stays 'docs/edge\.md' '(  aether device approve <device id>|  sudo aether-server device review|approval code for `sudo aether-server device)$' # people comparing the edge's refusal in refused.go
stays 'docs/install\.md' '`aether (login` and|link --claim <code>` on your computer)' # people comparing setup's steps in cmd/aether-server/install.go
stays 'docs/quickstart\.md' ' {7}aether (login|link --claim <server id>-<secret>|mcp|link my-server\.tail1234\.ts\.net)$' # people comparing setup's steps in cmd/aether-server/install.go
stays 'web/src/routes/members/invitations\.tsx' 'joins a computer with aether link' # the invitee, on another computer
# A server known only over the wire, which may predate cloudfield-server (v0.8.7):
stays '(cmd/aether/(link|servers)|internal/cli/edgepath)\.go' 'aether-server edge status' # an admin at that server's host
stays '(cmd/aether/slack\.go|web/src/routes/settings/notifications\.tsx)' 'sudo aether-server slack setup' # an admin at that server's host
stays 'web/src/(components/(connection-error|shell/connection)|routes/(devices/index|settings/connectors|onboarding/edge-link))\.tsx' 'aether-server (edge (status|claim-code)|device approve)' # an admin at that server's host
stays 'docs/dashboard-frontend\.md' 'and shows `sudo aether-server$' # an admin at that server's host: the dashboard's command, see connection-error.tsx
stays 'web/src/routes/onboarding/connect-step\.tsx' 'sudo aether-server setup' # an admin at a server no client gate has checked yet
stays '(internal/edge/(relay/http|service/universal)\.go|web/src/routes/settings/connectors\.tsx)' 'aether-server update' # an admin whose server is too old for connectors or this edge address
stays 'docs/(connectors|edge|edge-retire)\.md' '(an admin first runs `sudo aether-server update`|upgrade it: sudo aether-server update`|runs sudo aether-server update`|aether-server update`, `403 this server|   sudo aether-server update$)' # an admin whose server is too old for connectors or this edge address
stays 'docs/edge-retire\.md' '`aether-server install` writes' # an admin whose server is too old for this edge address
# The binary's directory is not writable, or the server has no root unit:
stays '(cmd/aether/update\.go|cmd/aether-server/update\.go|internal/(selfupdate/update|localgw/update|serverupdate/serverupdate)\.go|web/src/(components/(cli-)?update-banner\.tsx|store/updates\.ts)|docs/(install|local-gateway|dashboard-frontend|security|edge-retire)\.md)' 'sudo aether update' # a person where the CLI could not make its cloudfield name; sudo resets HOME
stays 'docs/local-gateway\.md' 'rename between its steps\. `sudo aether$' # a person where the CLI could not make its cloudfield name; sudo resets HOME
# Inside a session or sandbox, where only /opt/aether/aether-server exists:
stays 'cmd/aether-server/main\.go' 'usage: aether-server package-exchange' # agents and people in a session
stays 'cmd/aether-server/report\.go' 'aether-server report' # agents and people in a session
stays 'internal/codexapp/launch\.go' 'usage: aether-server codex-app-server' # a session terminal
stays 'internal/dictation/engine_linux\.go' 'usage: aether-server dictation engine' # the dictation container's stderr
stays 'docs/mcp-bridge\.md' '`aether-server mcp --assistant`' # the member assistant's sandbox
# An old client with no cloudfield name reads protocol.UpdateCommand:
stays 'internal/protocol/protocol\.go' 'UpdateCommand = "aether update"' # a client older than the server
stays '(CONTRIBUTING|docs/install)\.md' 'update this client first: run `aether update`' # people comparing the -32005 refusal
stays 'docs/local-gateway\.md' '"command":"aether update"' # people comparing the 426 body
# What an older build prints:
stays 'docs/edge-retire\.md' '(aether-server: usage: aether-server edge|adds `to move back:` with `sudo aether-server edge move$|older than this one prints `aether mcp`)' # a reader on that older build
stays 'docs/connectors\.md' '`aether mcp` is the same command under' # a reader with an older CLI
stays 'docs/agents\.md' '`aether help agents` if `cloudfield` is not found' # an agent on a host without the cloudfield name
# Program, process, file and unit names, not commands to type:
stays 'cmd/aether/register\.go' '"aether server update"' # namesServerUpdate: errors from servers before the rename
stays 'internal/serversetup/unit\.go' '"aether-server (config set <key> <value>|setup)"' # the server, against the installed unit byte for byte
stays 'internal/edge/(client/store|service/key)\.go' '"aether (device key|edge)"' # ssh: a key comment
stays 'cmd/aether-server/update\.go' 'ExecStart does not run `aether-server serve`' # a person reading the unit's ExecStart
stays 'docs/(failure-handling|install)\.md' "'aether-server serve'" # pgrep: the process's command line
stays 'docs/failure-handling\.md' '`aether-server (serve|mcp)` process' # a person finding the process
stays 'docs/testing\.md' 'staged `aether-server mcp` bridge' # people reading the soak test: the staged binary
stays 'scripts/install\.sh' '(`aether-server setup`, which needs a terminal| {24}`aether gui build`$|say "running aether-server setup")' # the installer names the file it runs; --help is printed before the links exist
stays 'android/app/src/main/kotlin/io/aether/android/(Gateway|UpdateNotice)\.kt' '"aether (gui \$why|update --check gave no answer)' # the Android app's error about its bundled sidecar; a phone has no shell
stays 'desktop/main\.js' 'aether gui (produced no handshake|printed an unparseable line)' # a log line nobody is told to act on
stays '(AGENTS|CLAUDE)\.md' 'add aether gui build to package' # contributors: an example of a past commit summary
stays '\.agents/skills/verify-cloudfield/SKILL\.md' 'runs `aether(-server serve --data-dir <run>/data| gui --json --port <port>)' # agents reading what the e2e harness runs: dist/aether-server and dist/aether by path
stays '[^:]*' 'git (-C [^ ]+ )?(remote [a-z-]+|push|fetch|pull)( -[^ ]+)* aether ' # git: the remote is named aether in every linked checkout
# A program's name before its version:
stays 'cmd/aether-server/main\.go' '"aether-server \%s serving SSH on' # an admin reading the server's journal
stays 'cmd/aether-server/update\.go' 'aether-server +\%s( -> | +started| +restarted onto| stays on its build| to reconnect its sessions| is up to date)' # an admin reading the update's progress
stays 'cmd/aether/update\.go' 'refusing to install aether-server \%s: it knows store schema' # an admin: the server build the CLI would install
stays 'internal/selfupdate/update\.go' 'Cloudfield wants to replace \%s with aether \%s\. ' # a person at the password prompt: the build that replaces this one
stays 'internal/serverupdate/serverupdate\.go' 'aether-server \%s is not older than the latest release' # an admin: the running build
stays 'internal/serverupdate/trial\.go' 'aether-server \%s started instead of' # an admin: the build that started
stays '(internal/edge/relay/http\.go|docs/(connectors|edge)\.md)' 'runs aether-server (\%s|<version>), which (has no MCP endpoint|does not serve the connector)' # a person reading the edge's refusal: the version that server runs
stays 'docs/edge-retire\.md' '`aether-server <version> \(<commit>\)`\. The last command' # an admin comparing status's version line
stays '\.agents/skills/verify-cloudfield/SKILL\.md' 'prints `aether <version> \(<commit>\)`' # agents comparing the version line

# The name Aether stands alone when no letter, digit or underscore touches
# it, when underscores that touch it lead to the line's edge or another
# character (Markdown's _Aether_), or when a string escape such as \n,
# \x1b, —, \033 or PowerShell's `n comes right before it. An identifier
# such as AetherDesktop or X_Aether_Y is not the name.
old_name='((^|[^A-Za-z0-9_])_*|(\\|`)[A-Za-z]|\\(x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|[0-7]{1,3}))Aether_*([^A-Za-z0-9_]|$)'
# Prints each git grep line on stdin whose text still matches the ERE $1
# once every excepted name in its file is replaced by @.
old_name_left() {
	sed -n -E -e h -e "$stays_names" -e 's/^[^:]*:[0-9]+://' -e "\\%$1%!d" -e g -e p
}

check_old_name() {
	matches=$(git grep --untracked -n -I -e Aether -- "$@" | old_name_left "$old_name")
	if [ -n "$matches" ]; then
		printf '%s\n' "$matches"
		failed=1
	fi
}

check_old_name 'internal/edge/service/templates' 'packaging/claude-connector' \
	'packaging/chatgpt-plugin' 'android/listing' 'docs' ':(exclude)docs/plans'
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
matches=$(git grep --untracked -n -I -e Aether -- \
	'cmd' 'internal' 'desktop' 'android/app/src/main' 'scripts' 'images' \
	'packaging/systemd' 'web/dev-server.mjs' 'Makefile' '*.md' \
	':(exclude)docs' ':(exclude)research' ':(exclude)android/listing' \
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

# A hint that tells a person to type aether or aether-server and one of its
# commands, a <placeholder> or a format verb says cloudfield or
# cloudfield-server; so does a code span or sudo that ends a line with the
# old name, as a hard-wrapped hint does. The commands are the client's
# register calls, every name on a case line of the server's dispatch
# switch, and help. The boundary is the old name's, and a /, . or - before
# it makes a path, host or file name. % is escaped for old_name_left's sed.
registered=$(git grep --untracked -h -A1 'register(command{' -- 'cmd/aether/*.go' ':(exclude)*_test.go')
client_commands=$(printf '%s\n' "$registered" |
	sed -n -E 's/^[[:space:]]*name:[[:space:]]*"([^"]+)",$/\1|/p' | tr -d '\n')
if [ "$(printf '%s\n' "$registered" | grep -c 'register(command{')" -ne \
	"$(($(printf '%s' "$client_commands" | tr -cd '|' | wc -c)))" ]; then
	echo 'public audit: each register(command{ in cmd/aether needs its name: "<command>", on the next line' >&2
	failed=1
fi
server_commands=$(sed -n -E '/^[[:space:]]case "/{s/^[[:space:]]case (.*):.*/\1/;s/"([^"]+)"(, )?/\1|/g;p;}' cmd/aether-server/main.go | tr -d '\n')
command_end='([^A-Za-z0-9_-]|$)|<[a-z]|\%[sqv]|\%\[[0-9]+\][sqv]'
typed_hint='((^|[^A-Za-z0-9_./-])_*|(\\|`)[A-Za-z]|\\(x[0-9A-Fa-f]{2}|u[0-9A-Fa-f]{4}|[0-7]{1,3}))(aether +(('"$client_commands"'help)'"$command_end"')|aether-server +(('"$server_commands"'help)'"$command_end"'))|(`|sudo )aether(-server)? *$'
matches=$(git grep --untracked -n -I -e aether -- \
	'cmd/*.go' 'internal/*.go' 'web/src' 'desktop/*.js' 'android/app/src/main' \
	'scripts/*.sh' 'scripts/*.ps1' '*.md' ':(exclude)docs/plans' ':(exclude)research' \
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

if [ "$failed" -ne 0 ]; then
	echo 'public audit: FAIL' >&2
	exit 1
fi

echo 'public audit: PASS'
