#!/usr/bin/env bash
# Real-process edge proof: builds aether-edge, aether-server and the client
# from a worktree of a git ref, starts each as its own process on loopback
# with test data only, and writes a transcript of the real commands.
#
# usage: run-proof.sh <git-ref> <transcript.md> [--backup-restore] [--device-limit] [--regional-two-keys]
#
# --regional-two-keys also runs `aether-edge relay` as its own process on
# loopback (--dev-listen, plain HTTP), restarts the edge with
# --regional-relays naming it, and walks one key, two keys, wrong keys,
# malformed key lists, origin/main's relay on two keys, and an edge restart
# while the relay carries a connection. Throwaway keys come from openssl;
# their private halves only ever pass through a pipe.
#
# Stand-in: fakegh (this directory) plays github.com and api.github.com.
# The edge runs in its own user+mount namespace (unshare -rm) whose
# /etc/hosts maps those two names to fakegh's loopback address, with
# SSL_CERT_FILE naming fakegh's throwaway CA. Nothing reaches GitHub.
set -u

R=/tmp/edge-build/real-edge-proof
REPO=/workspace
ref=${1:?usage: run-proof.sh <git-ref> <transcript.md> [--backup-restore] [--device-limit] [--regional-two-keys]}
T=${2:?transcript path}
BACKUP=0
LIMIT=0
REGIONAL=0
for a in "${@:3}"; do
	case $a in
	--backup-restore) BACKUP=1 ;;
	--device-limit) LIMIT=1 ;;
	--regional-two-keys) REGIONAL=1 ;;
	*) echo "unknown option $a" >&2; exit 2 ;;
	esac
done

export GOTOOLCHAIN=go1.26.11
PIDS=()
FAILS=()
STARTED=$(date +%s)

# ---------- helpers ----------
ts() { date -u +%H:%M:%S.%3N; }
say() { printf '%s\n' "$*" >>"$T"; }
redact() {
	if [ -n "${CLAIM_SECRET:-}" ]; then sed -e "s/${CLAIM_SECRET}/<claim-secret>/g"; else cat; fi
}
fail() { FAILS+=("$*"); say "**FAIL: $***"; say ''; }
# shortpath replaces the run directory with $W in what the transcript shows.
shortpath() { sed -e "s#${W}#\$W#g" -e "s#${BIN}#\$BIN#g" -e "s#${MAINBIN:-/nonexistent-main}#\$MAINBIN#g"; }
# run DISPLAY CMD...: runs CMD, appends "$ DISPLAY", its output and exit code.
run() {
	local disp=$1
	shift
	local out rc
	out=$("$@" 2>&1)
	rc=$?
	{
		printf '[%s] $ %s\n' "$(ts)" "$disp"
		[ -n "$out" ] && printf '%s\n' "$out"
		printf '[exit %d]\n\n' "$rc"
	} | redact | shortpath >>"$T"
	LAST=$out
	return $rc
}
code_start() { say '```text'; }
code_end() { say '```'; say ''; }
alive() { [ -e "/proc/$1" ] && ! grep -q '^State:[[:space:]]*Z' "/proc/$1/status" 2>/dev/null; }
# wait_until SECONDS CMD...: polls CMD every 0.2 s until it succeeds; 1 on timeout.
wait_until() {
	local lim=$1
	shift
	local end=$((SECONDS + lim))
	while ! "$@" >/dev/null 2>&1; do
		[ $SECONDS -ge $end ] && return 1
		sleep 0.2
	done
}
not_alive() { ! alive "$1"; }
# start_bg NAME STDIN CMD...: starts CMD in the background, logs to logs/NAME.log.
start_bg() {
	local name=$1 in=$2
	shift 2
	"$@" <"$in" >"$W/logs/$name.log" 2>&1 &
	local p=$!
	PIDS+=("$p")
	eval "PID_${name//-/_}=$p"
	printf '[%s] started %s, pid %s: %s\n' "$(ts)" "$name" "$p" "$*" | redact | shortpath >>"$T"
}
pid_of() { local v="PID_${1//-/_}"; echo "${!v}"; }
# stop NAME [SECONDS]: SIGTERM to the recorded pid, bounded wait, SIGKILL after.
stop() {
	local name=$1 lim=${2:-30} p
	p=$(pid_of "$1")
	if ! alive "$p"; then wait "$p" 2>/dev/null; return 0; fi
	kill -TERM "$p"
	if ! wait_until "$lim" not_alive "$p"; then
		say "[$(ts)] $name (pid $p) still runs ${lim}s after SIGTERM; SIGKILL"
		kill -KILL "$p"
		wait_until 5 not_alive "$p"
	fi
	wait "$p" 2>/dev/null
	local rc=$?
	say "[$(ts)] $name (pid $p) exited with status $rc"
}
cleanup() {
	exec 7>&- 2>/dev/null
	for p in "${PIDS[@]}"; do
		if alive "$p"; then kill -TERM "$p" 2>/dev/null; fi
	done
	for p in "${PIDS[@]}"; do
		wait_until 30 not_alive "$p" || kill -KILL "$p" 2>/dev/null
		wait "$p" 2>/dev/null
	done
}
trap cleanup EXIT
metric() { curl -fsS -m 5 "http://127.0.0.1:$MP/metrics" | grep -E "^aether_edge_($1)"; }
port_free() { ! (exec 3<>"/dev/tcp/$1/$2") 2>/dev/null; }

# ---------- build ----------
if [[ $ref == origin/* ]]; then git -C "$REPO" fetch -q origin "${ref#origin/}" || exit 1; fi
SHA=$(git -C "$REPO" rev-parse --verify "$ref^{commit}") || exit 1
git -C "$REPO" fetch -q origin main || exit 1
MAINSHA=$(git -C "$REPO" rev-parse --verify origin/main^{commit})
noaether() { env $(env | grep -o '^AETHER_[A-Z_]*' | sed 's/^/-u /') "$@"; }
build() { # build SHA -> $R/bin/<sha12>
	local sha=$1 short=${1:0:12}
	local wt=$R/wt/$short out=$R/bin/$short
	if [ -x "$out/aether-edge" ] && [ -x "$out/aether-server" ] && [ -x "$out/aether" ]; then echo "$out"; return 0; fi
	[ -d "$wt" ] || git -C "$REPO" worktree add -q --detach "$wt" "$sha" >&2 || return 1
	mkdir -p "$out"
	(cd "$wt" && noaether go build -o "$out/" ./cmd/aether ./cmd/aether-edge ./cmd/aether-server) >&2 || return 1
	echo "$out"
}
BIN=$(build "$SHA") || { echo "build of $SHA failed" >&2; exit 1; }
MAINBIN=""
if [ $BACKUP = 1 ] || [ $REGIONAL = 1 ]; then MAINBIN=$(build "$MAINSHA") || { echo "build of origin/main failed" >&2; exit 1; }; fi
(cd "$R/fakegh" && GOTOOLCHAIN=local go build -o "$R/bin/fakegh" .) || exit 1

# ---------- run directory and ports ----------
W=$(mktemp -d /tmp/edge-build/real-edge-proof/runs/run-XXXXXX 2>/dev/null || { mkdir -p "$R/runs" && mktemp -d "$R/runs/run-XXXXXX"; })
chmod 700 "$W"
mkdir -p "$W/logs" "$W/alice-laptop/home" "$W/alice-phone/home" "$W/server-home"
for _ in $(seq 50); do
	EP=$((40000 + RANDOM % 9000)); MP=$((EP + 1)); SP=$((EP + 2))
	RIP=127.0.0.2; RP=$((EP + 3)); RMP=$((EP + 4)); XP=$((EP + 5)); XMP=$((EP + 6))
	GHIP=127.77.$((1 + RANDOM % 250)).1
	port_free 127.0.0.1 $EP && port_free 127.0.0.1 $MP && port_free 127.0.0.1 $SP && port_free $GHIP 443 &&
		port_free $RIP $RP && port_free 127.0.0.1 $RMP && port_free 127.0.0.1 $XP && port_free 127.0.0.1 $XMP && break
done
EDGE=http://127.0.0.1:$EP
SIGNIN=http://localhost:$EP
mkfifo "$W/hold.fifo"
exec 7<>"$W/hold.fifo"
printf 'proof-fake-client-secret\n' >"$W/gh-client-secret"
chmod 600 "$W/gh-client-secret"
cp /etc/hosts "$W/hosts"
printf '%s github.com\n%s api.github.com\n' "$GHIP" "$GHIP" >>"$W/hosts"
mkdir -m 700 "$W/edge-data"
printf 'data-dir = %s\naddr = 127.0.0.1:%s\nedge-url = %s\nedge-access = account\n' "$W/server-data" "$SP" "$EDGE" >"$W/server.conf"

: >"$T"
say "# Real-process edge proof: $ref"
say ''
say "- ref \`$ref\` = \`$SHA\`; built with \`go build ./cmd/aether ./cmd/aether-edge ./cmd/aether-server\` (GOTOOLCHAIN=$GOTOOLCHAIN) from a worktree of that commit into \`\$BIN\` = \`$BIN\`."
[ -n "$MAINBIN" ] && say "- origin/main = \`$MAINSHA\`, built the same way into \`\$MAINBIN\` = \`$MAINBIN\`."
say "- run directory \`\$W\` = \`$W\`; $(nproc) CPUs, load $(cut -d' ' -f1-3 /proc/loadavg), started $(date -u +%FT%TZ)."
say "- recipe: \`$R/run-proof.sh $*\`"
say ''
say '## What runs, and what stands in'
say ''
say "Separate processes, each started below with its pid: \`fakegh\` (stand-in for github.com and api.github.com on https://$GHIP:443, throwaway CA), \`aether-edge serve\` (the real binary, \`--dev-listen\` plain HTTP on 127.0.0.1:$EP, metrics on 127.0.0.1:$MP, own data directory \`\$W/edge-data\`), \`aether-server serve\` (the real binary, SSH on 127.0.0.1:$SP, \`edge-url $EDGE\`, \`edge-access account\`), and the real \`aether\` client as one process per command, with two client installs (\`alice-laptop\`, \`alice-phone\`), each its own config directory."
say ''
say "Stand-ins: GitHub is \`fakegh\`; the edge reaches it because it runs in its own user and mount namespace (\`unshare -rm\`) whose \`/etc/hosts\` maps github.com and api.github.com to $GHIP, with \`SSL_CERT_FILE\` naming fakegh's CA. The person's browser is \`curl\` with a cookie jar; at fakegh's authorize page the browser adds \`login=<user>\` to choose who approves. The edge serves plain HTTP on loopback (\`--dev-listen\`), with no TLS, nginx or public DNS. The server runs without Docker (none on this host): sessions cannot start, which nothing below needs; relayed SSH carries the server's control channel (\`aether status\`, \`device\`) and git (\`git ls-remote\`/\`push\` with \`aether edge-ssh\`). A held relayed connection is \`aether edge-ssh <host> \"git-upload-pack '<workspace>.git'\"\` with a stdin that never sends: the server advertises its refs and waits."
say ''
REGIONAL_NOTE="With \`--regional-two-keys\`, also \`aether-edge relay\` (the real binary, a separate process: \`--dev-listen\` plain HTTP on $RIP:$RP, origin \`http://$RIP:$RP\`, metrics on 127.0.0.1:$RMP, own data directory \`\$W/relay-data\`), and the edge restarted with \`--regional-relays http://$RIP:$RP\`. The docs allow an \`http://\` relay origin only on a loopback host with \`--dev-listen\`, and a server measures an \`http://\` relay only when its edge is at an \`http://\` origin; so relay, edge and server speak plain HTTP here and no TLS, certificate or host name is involved. The relay is on 127.0.0.2, not 127.0.0.1: the edge refuses a relay on a host of its own address pairs (a first attempt on 127.0.0.1 got \`aether-edge: --regional-relays: http://127.0.0.1:<port> is on 127.0.0.1, a host of this edge's address pairs; a regional relay runs on a host of its own\`, transcript \`proof-1657-attempt1.md\`). The relays refused at start listen (if they started) on 127.0.0.1:$XP."
[ $REGIONAL = 1 ] && say "$REGIONAL_NOTE" && say ''
say "Client commands below are shown as \`[device] aether ...\`; each runs as \`env -i PATH=/usr/bin:/bin HOME=\$W/<device>/home AETHER_CONFIG_DIR=\$W/<device>/config AETHER_NO_UPDATE_CHECK=1 GIT_SSH_COMMAND='\$BIN/aether edge-ssh' timeout 60 \$BIN/aether ...\` in \`\$W/<device>/home\`. The claim secret is replaced by \`<claim-secret>\`; the client never prints its device token."
say ''

# client env
cfenv() { local dev=$1; shift; env -i PATH=/usr/bin:/bin HOME="$W/$dev/home" AETHER_CONFIG_DIR="$W/$dev/config" AETHER_NO_UPDATE_CHECK=1 GIT_SSH_COMMAND="$BIN/aether edge-ssh" "$@"; }
cf() { local dev=$1; shift; (cd "$W/$dev/home" && cfenv "$dev" timeout 60 "$BIN/aether" "$@"); }
cfgit() { local dev=$1; shift; (cd "$W/$dev/home" && cfenv "$dev" timeout 60 git -c user.name=Proof -c user.email=proof@example.test "$@"); }
srv() { env -i PATH=/usr/bin:/bin HOME="$W/server-home" "$BIN/aether-server" "$@" --config "$W/server.conf"; }
edgecmd() { local bin=$1; shift; env -i PATH=/usr/bin:/bin HOME="$W" "$bin" "$@"; }
enrolled() { grep -c 'relay: server enrolled' "$W/logs/$1.log" 2>/dev/null; }
enrolled_claimed() { grep -q 'relay: server enrolled.*state=claimed' "$W/logs/$1.log"; }
EDGE_EXTRA=()
start_edge() { # start_edge NAME BINARY
	start_bg "$1" /dev/null env -i PATH=/usr/bin:/bin HOME="$W" SSL_CERT_FILE="$W/fakegh-ca.pem" \
		unshare -rm sh -c 'mount --bind "$0" /etc/hosts && exec "$@"' "$W/hosts" \
		"$2" serve --dev-listen "127.0.0.1:$EP" --metrics-listen "127.0.0.1:$MP" --data "$W/edge-data" \
		--signin-origin "$SIGNIN" --relay-origin "$EDGE" --github-client-id proof-fake-client-id \
		--github-client-secret-file "$W/gh-client-secret" "${EDGE_EXTRA[@]}"
	wait_until 30 curl -fsS -m 2 "http://127.0.0.1:$MP/healthz" || fail "$1 did not answer /healthz within 30 s"
}
# browser USER CODE: a person's browser signs in at the edge with fakegh and confirms CODE.
browser() {
	local user=$1 code=$2 jar=$W/$1-$RANDOM.jar loc st csrf
	say "[$(ts)] browser ($user): curl with cookie jar"
	loc=$(curl -sS -m 10 -c "$jar" -b "$jar" -o /dev/null -w '%{http_code} %{redirect_url}' "$SIGNIN/signin/github?next=/device")
	say "  GET $SIGNIN/signin/github?next=/device -> ${loc%%\?*}?<client_id, PKCE challenge, state>"
	st=$(curl -sS -m 10 --resolve "github.com:443:$GHIP" --cacert "$W/fakegh-ca.pem" -o /dev/null -w '%{http_code} %{redirect_url}' "${loc#* }&login=$user")
	say "  GET https://github.com/login/oauth/authorize?...&login=$user (fakegh) -> ${st%%\?*}?<code, state>"
	st=$(curl -sS -m 10 -c "$jar" -b "$jar" -o /dev/null -w '%{http_code} %{redirect_url}' "${st#* }")
	say "  GET $SIGNIN/signin/github/callback?<code, state> -> $st"
	csrf=$(curl -sS -m 10 -c "$jar" -b "$jar" "$SIGNIN/device" | grep -o 'name="csrf" value="[^"]*"' | head -1 | sed 's/.*value="//;s/"$//')
	st=$(curl -sS -m 10 -c "$jar" -b "$jar" -o /dev/null -w '%{http_code}' --data-urlencode "csrf=$csrf" --data-urlencode "user_code=$code" "$SIGNIN/device")
	say "  POST $SIGNIN/device user_code=$code -> $st"
	csrf=$(curl -sS -m 10 -c "$jar" -b "$jar" "$SIGNIN/device" | grep -o 'name="csrf" value="[^"]*"' | head -1 | sed 's/.*value="//;s/"$//')
	st=$(curl -sS -m 10 -c "$jar" -b "$jar" -o "$jar.page" -w '%{http_code}' --data-urlencode "csrf=$csrf" --data-urlencode "user_code=$code" --data-urlencode decision=approve "$SIGNIN/device/confirm")
	say "  POST $SIGNIN/device/confirm decision=approve -> $st: $(grep -o '[^>]*is signed in[^<]*' "$jar.page" | head -1)"
}
# login DEVICE USER: aether login --json in the background, the browser confirms its code.
login() {
	local dev=$1 user=$2
	start_bg "login-$dev" /dev/null bash -c 'cd "$0" && exec "$@"' "$W/$dev/home" env -i PATH=/usr/bin:/bin HOME="$W/$dev/home" AETHER_CONFIG_DIR="$W/$dev/config" AETHER_NO_UPDATE_CHECK=1 timeout 120 "$BIN/aether" login --edge "$EDGE" --label "$dev" --json
	say "  (that is: [$dev] aether login --edge $EDGE --label $dev --json)"
	wait_until 30 grep -q user_code "$W/logs/login-$dev.log" || { fail "login $dev printed no code"; return 1; }
	local code
	code=$(head -1 "$W/logs/login-$dev.log" | sed -n 's/.*"user_code":"\([^"]*\)".*/\1/p')
	browser "$user" "$code"
	wait_until 30 not_alive "$(pid_of "login-$dev")"
	wait "$(pid_of "login-$dev")"
	local rc=$?
	say "[$(ts)] [$dev] aether login exited $rc; its output:"
	sed 's/^/  /' "$W/logs/login-$dev.log" | shortpath >>"$T"
	grep -q '"state":"signed_in"' "$W/logs/login-$dev.log" || { fail "login $dev did not sign in"; return 1; }
}
# hold NAME DEVICE: a relayed connection that stays open; returns once refs were advertised or it ended.
hold() {
	local name=$1 dev=$2
	start_bg "$name" "$W/hold.fifo" bash -c 'cd "$0" && exec "$@"' "$W/$dev/home" env -i PATH=/usr/bin:/bin HOME="$W/$dev/home" AETHER_CONFIG_DIR="$W/$dev/config" AETHER_NO_UPDATE_CHECK=1 timeout 900 "$BIN/aether" edge-ssh "$HOST" "git-upload-pack '$WS.git'"
	say "  (that is: [$dev] aether edge-ssh $HOST \"git-upload-pack '$WS.git'\" < a FIFO nobody writes)"
	wait_until 20 held_or_ended "$name"
}
held_or_ended() { grep -q 'multi_ack' "$W/logs/$1.log" || not_alive "$(pid_of "$1")"; }
show_held() { say "  $1 output so far: $(tr -c '[:print:]\n' '.' <"$W/logs/$1.log" | head -c 300 | tr '\n' ' ')"; }

# ---------- 1. fake GitHub ----------
say '## 1. Start fake GitHub, the edge and the server'
say ''
code_start
start_bg fakegh /dev/null "$R/bin/fakegh" -listen "$GHIP:443" -ca "$W/fakegh-ca.pem"
wait_until 15 curl -sS -m 2 --resolve "github.com:443:$GHIP" --cacert "$W/fakegh-ca.pem" -o /dev/null https://github.com/ || fail "fakegh not up"
start_edge edge-1 "$BIN/aether-edge"
run "cat /proc/$PID_edge_1/cmdline   # the edge's own process" sh -c "tr '\\0' ' ' </proc/$PID_edge_1/cmdline; echo; grep -E '^(Name|PPid|Uid)' /proc/$PID_edge_1/status"
run "sed -n 1,3p logs/edge-1.log" sed -n 1,3p "$W/logs/edge-1.log"
start_bg server /dev/null env -i PATH=/usr/bin:/bin HOME="$W/server-home" AETHER_NO_UPDATE_CHECK=1 "$BIN/aether-server" serve --config "$W/server.conf"
run "cat \$W/server.conf" cat "$W/server.conf"
wait_until 30 grep -q 'relay: server enrolled' "$W/logs/edge-1.log" || fail "server did not enroll at the edge within 30 s"
run "grep -E 'edge|serving SSH' logs/server.log" grep -E 'edge:|serving SSH' "$W/logs/server.log"
run "grep 'server enrolled' logs/edge-1.log" grep 'server enrolled' "$W/logs/edge-1.log"
code_end

# ---------- 2. sign in, claim, run a command ----------
say '## 2. A client signs in with (fake) GitHub, claims the server and runs commands through the edge'
say ''
code_start
login alice-laptop alice
CLAIM_OUT=$(srv edge claim-code 2>&1)
CLAIM_RC=$?
CLAIM=$(printf '%s\n' "$CLAIM_OUT" | grep -o 'link --claim [^ ]*' | head -1 | cut -d' ' -f3)
SERVER_ID=${CLAIM%-*}
CLAIM_SECRET=${CLAIM##*-}
[ -n "$CLAIM_SECRET" ] || { CLAIM_SECRET=no-claim-secret; fail "no claim code"; }
{ printf '[%s] $ aether-server edge claim-code --config $W/server.conf\n%s\n[exit %d]\n\n' "$(ts)" "$CLAIM_OUT" "$CLAIM_RC"; } | redact | shortpath >>"$T"
HOST=$SERVER_ID.edge.aether.invalid
run "[alice-laptop] aether link --claim $SERVER_ID-<claim-secret> --edge $EDGE" cf alice-laptop link --claim "$CLAIM" --edge "$EDGE" || fail "claim"
run "[alice-laptop] aether status" cf alice-laptop status || fail "aether status through the edge"
run "[alice-laptop] aether workspace init project" cf alice-laptop workspace init project
WS=$(printf '%s\n' "$LAST" | grep -o 'ws-[a-z0-9]*' | head -1)
run "[alice-laptop] git init -q -b main project && git -C project commit -q --allow-empty -m 'proof commit'" sh -c "cd '$W/alice-laptop/home' && git init -q -b main project && git -C project -c user.name=Proof -c user.email=proof@example.test commit -q --allow-empty -m 'proof commit' && git -C project log --oneline"
run "[alice-laptop] git -C project push ssh://aether@$HOST/$WS.git main   # GIT_SSH_COMMAND=aether edge-ssh" cfgit alice-laptop -C project push "ssh://aether@$HOST/$WS.git" main || fail "git push through the edge"
run "[alice-laptop] git ls-remote ssh://aether@$HOST/$WS.git" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git" || fail "git ls-remote through the edge"
run "aether-server edge status --config \$W/server.conf" srv edge status
code_end

# ---------- 3. edge restart in the middle of an open relayed connection ----------
say '## 3. Restart the edge process while a relayed connection is open'
say ''
code_start
hold held-1 alice-laptop
show_held held-1
alive "$PID_held_1" || fail "held-1 ended before the restart"
run "curl -s 127.0.0.1:$MP/metrics | grep -E 'aether_edge_(splices|servers)'" metric 'splices|servers\{'
SRVLINES=$(wc -l <"$W/logs/server.log")
T0=$SECONDS
say "[$(ts)] kill -TERM $PID_edge_1   # the edge process"
kill -TERM "$PID_edge_1"
HELD_END=""
end=$((SECONDS + 60))
while [ $SECONDS -lt $end ]; do
	[ -z "$HELD_END" ] && not_alive "$PID_held_1" && HELD_END=$((SECONDS - T0)) && say "[$(ts)] held-1 (pid $PID_held_1) ended, ${HELD_END}s after SIGTERM to the edge"
	not_alive "$PID_edge_1" && [ -n "$HELD_END" ] && break
	sleep 0.2
done
stop edge-1 5
[ -z "$HELD_END" ] && fail "held-1 still open 60 s after the edge was stopped"
wait "$PID_held_1" 2>/dev/null
say "[$(ts)] held-1 exit status $?"
run "tail -n 4 logs/edge-1.log" tail -n 4 "$W/logs/edge-1.log"
run "tail -c 400 logs/held-1.log   # the client's side" sh -c "tail -c 400 '$W/logs/held-1.log' | tr -c '[:print:]\n' '.'"
start_edge edge-2 "$BIN/aether-edge"
wait_until 90 enrolled_claimed edge-2 || fail "the server did not enroll again within 90 s of the new edge"
say "[$(ts)] server enrolled at the new edge process, $((SECONDS - T0))s after the SIGTERM"
run "tail -n +$((SRVLINES + 1)) logs/server.log | grep edge" sh -c "tail -n +$((SRVLINES + 1)) '$W/logs/server.log' | grep -E 'edge:'"
run "grep 'server enrolled' logs/edge-2.log" grep 'server enrolled' "$W/logs/edge-2.log"
run "curl -s 127.0.0.1:$MP/metrics | grep -E 'aether_edge_(splices|servers)'" metric 'splices|servers\{'
run "[alice-laptop] git ls-remote ssh://aether@$HOST/$WS.git   # a new relayed connection" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git" || fail "new relayed connection after the restart"
run "[alice-laptop] aether device list" cf alice-laptop device list || fail "control channel after the restart"
code_end

# ---------- 4. device revoke closes a live connection ----------
say '## 4. An admin revokes a device: its live relayed connection closes'
say ''
code_start
login alice-phone alice
run "[alice-phone] aether link $SERVER_ID --edge $EDGE" cf alice-phone link "$SERVER_ID" --edge "$EDGE" || fail "second device link"
hold held-phone alice-phone
show_held held-phone
alive "$PID_held_phone" || fail "held-phone ended before the revoke"
run "curl -s 127.0.0.1:$MP/metrics | grep aether_edge_splices" metric splices
run "[alice-laptop] aether device list" cf alice-laptop device list
PHONE_DEV=$(printf '%s\n' "$LAST" | grep -w alice-phone | awk '{print $1}' | head -1)
T0=$SECONDS
run "[alice-laptop] aether device revoke $PHONE_DEV" cf alice-laptop device revoke "$PHONE_DEV" || fail "device revoke"
if wait_until 30 not_alive "$PID_held_phone"; then
	say "[$(ts)] held-phone (pid $PID_held_phone) ended within $((SECONDS - T0))s of the revoke"
else
	fail "held-phone still open 30 s after the revoke"
fi
wait "$PID_held_phone" 2>/dev/null
say "[$(ts)] held-phone exit status $?"
run "tail -c 400 logs/held-phone.log" sh -c "tail -c 400 '$W/logs/held-phone.log' | tr -c '[:print:]\n' '.'"
run "curl -s 127.0.0.1:$MP/metrics | grep aether_edge_splices" metric splices
run "[alice-phone] git ls-remote ssh://aether@$HOST/$WS.git   # the revoked device again" cfgit alice-phone ls-remote "ssh://aether@$HOST/$WS.git" && fail "the revoked device connected again"
run "[alice-laptop] aether device list" cf alice-laptop device list
code_end

# ---------- 5. per-device connection limit ----------
if [ $LIMIT = 1 ]; then
	say '## 5. One device opens more relayed connections than its limit'
	say ''
	code_start
	n=0
	REFUSED=""
	for i in $(seq 1 24); do
		hold "lim-$i" alice-laptop
		if alive "$(pid_of "lim-$i")" && grep -q multi_ack "$W/logs/lim-$i.log"; then
			n=$i
		else
			wait "$(pid_of "lim-$i")" 2>/dev/null
			REFUSED=$i
			say "[$(ts)] lim-$i exit status $?"
			run "cat logs/lim-$i.log   # connection $i of one device" cat "$W/logs/lim-$i.log"
			break
		fi
		[ $((i % 4)) = 0 ] && run "curl -s 127.0.0.1:$MP/metrics | grep aether_edge_splices   # after $i held" metric splices
	done
	say "[$(ts)] held open at once by alice-laptop: $n; refused: connection ${REFUSED:-none}"
	[ -z "$REFUSED" ] && fail "no connection of alice-laptop was refused after 24"
	run "curl -s 127.0.0.1:$MP/metrics | grep -E 'aether_edge_(splices|refusals)'" metric 'splices|refusals'
	run "[alice-laptop] git ls-remote ssh://aether@$HOST/$WS.git   # one more while the $n are held" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git"
	for i in $(seq 1 "$n"); do stop "lim-$i" 10 >/dev/null; done
	say "[$(ts)] stopped the $n held clients (SIGTERM by pid)"
	wait_until 10 sh -c "curl -fsS -m 2 http://127.0.0.1:$MP/metrics | grep -q '^aether_edge_splices 0'"
	run "curl -s 127.0.0.1:$MP/metrics | grep aether_edge_splices   # after they closed" metric splices
	run "[alice-laptop] git ls-remote ssh://aether@$HOST/$WS.git   # admitted again" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git" || fail "connection after the limit test"
	code_end
fi

# ---------- 6. backup, restore, open with origin/main's binary ----------
if [ $BACKUP = 1 ]; then
	say '## 6. Backup while the edge runs, restore, then run origin/main'"'"'s edge on the data directory'
	say ''
	code_start
	mkdir -m 700 "$W/backups"
	run "aether-edge accounts list --data \$W/edge-data   # while the edge runs" edgecmd "$BIN/aether-edge" accounts list --data "$W/edge-data"
	run "aether-edge servers list --data \$W/edge-data" edgecmd "$BIN/aether-edge" servers list --data "$W/edge-data"
	run "aether-edge backup --data \$W/edge-data --with-key \$W/backups/" edgecmd "$BIN/aether-edge" backup --data "$W/edge-data" --with-key "$W/backups/" || fail "backup"
	run "ls -l \$W/backups" ls -l "$W/backups"
	BK=$(ls "$W/backups"/*.db | head -1)
	run "aether-edge restore --data \$W/edge-data \$W/backups/$(basename "$BK")   # edge still running: refused" edgecmd "$BIN/aether-edge" restore --data "$W/edge-data" "$BK" && fail "restore ran while the edge runs"
	stop edge-2 60
	run "aether-edge restore --data \$W/edge-data --key \$W/backups/$(basename "$BK").key \$W/backups/$(basename "$BK")" edgecmd "$BIN/aether-edge" restore --data "$W/edge-data" --key "$BK.key" "$BK" || fail "restore"
	run "ls -l \$W/edge-data \$W/edge-data/backups" ls -l "$W/edge-data" "$W/edge-data/backups"
	run "\$MAINBIN/aether-edge schema --json --data \$W/edge-data   # origin/main's binary" edgecmd "$MAINBIN/aether-edge" schema --json --data "$W/edge-data" || fail "main schema"
	run "\$MAINBIN/aether-edge accounts list --data \$W/edge-data" edgecmd "$MAINBIN/aether-edge" accounts list --data "$W/edge-data" || fail "main accounts list"
	run "\$MAINBIN/aether-edge servers list --data \$W/edge-data" edgecmd "$MAINBIN/aether-edge" servers list --data "$W/edge-data" || fail "main servers list"
	T0=$SECONDS
	start_edge edge-main "$MAINBIN/aether-edge"
	run "cat /proc/$PID_edge_main/cmdline" sh -c "tr '\\0' ' ' </proc/$PID_edge_main/cmdline; echo"
	wait_until 90 enrolled_claimed edge-main || fail "the server did not enroll at origin/main's edge within 90 s"
	say "[$(ts)] server enrolled at origin/main's edge, $((SECONDS - T0))s after it started"
	run "grep -E 'serving|server enrolled' logs/edge-main.log" grep -E 'serving|server enrolled' "$W/logs/edge-main.log"
	run "[alice-laptop] git ls-remote ssh://aether@$HOST/$WS.git   # through origin/main's edge, restored data" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git" || fail "connection through main's edge"
	run "[alice-laptop] aether status" cf alice-laptop status || fail "status through main's edge"
	run "curl -s 127.0.0.1:$MP/metrics | grep -E 'aether_edge_(splices|servers)\\{'" metric 'servers\{'
	code_end
fi

# ---------- 7. regional relay with one and two edge keys ----------
if [ $REGIONAL = 1 ]; then
	CUR_EDGE=edge-2
	[ $BACKUP = 1 ] && CUR_EDGE=edge-main
	pubkey() { openssl genpkey -algorithm ed25519 2>/dev/null | openssl pkey -pubout -outform DER 2>/dev/null | tail -c 32 | base64 -w0; }
	start_relay() { # start_relay NAME KEYS
		start_bg "$1" /dev/null env -i PATH=/usr/bin:/bin HOME="$W" "$BIN/aether-edge" relay --dev-listen "$RIP:$RP" \
			--metrics-listen "127.0.0.1:$RMP" --data "$W/relay-data" --regional-origin "http://$RIP:$RP" --public-key "$2"
		wait_until 30 curl -fsS -m 2 "http://127.0.0.1:$RMP/healthz" || fail "$1 did not answer /healthz within 30 s"
	}
	# refused_relay DISPLAY BINARY KEYS: a relay start that must refuse; it would listen on $XP.
	refused_relay() {
		run "$1" timeout 15 env -i PATH=/usr/bin:/bin HOME="$W" "$2" relay --dev-listen "127.0.0.1:$XP" \
			--metrics-listen "127.0.0.1:$XMP" --data "$W/relay-x-data" --regional-origin "http://127.0.0.1:$XP" --public-key "$3"
		local rc=$?
		if [ $rc = 0 ] || [ $rc = 124 ]; then fail "the relay started on: $1 (exit $rc)"; fi
	}
	relay_metric() { curl -fsS -m 5 "http://127.0.0.1:$RMP/metrics" | grep -E '^aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'; }
	relay_info() { curl -sS -m 5 -H 'Aether-Edge-Version: 1' "http://$RIP:$RP/v1/relay"; echo; }
	relays_list() { edgecmd "$BIN/aether-edge" relays list --metrics-listen "127.0.0.1:$MP"; }
	relay_state() { relays_list | awk -v o="http://$RIP:$RP" -v s="$1" '$1 == o && $2 == s { f = 1 } END { exit !f }'; }
	relay_carries() { relay_metric | grep -q "^aether_edge_splices $1\$"; }
	chosen_since() { tail -n +$(($1 + 1)) "$W/logs/server.log" | grep -q 'regional relay chosen'; }
	# probe_wait: the edge probes each relay every 20 s; 22 s guarantees a probe of the relay now running.
	probe_wait() { say "[$(ts)] sleep 22   # longer than the edge's 20 s probe interval"; sleep 22; }
	RLS="aether-edge relays list --metrics-listen 127.0.0.1:$MP"
	RMET="curl -s 127.0.0.1:$RMP/metrics | grep -E 'aether_edge_(splices|relayed_bytes_total|regional_waiting|refusals)'   # the relay's metrics"
	RINFO="curl -s -H 'Aether-Edge-Version: 1' http://$RIP:$RP/v1/relay"
	LSR="[alice-laptop] git ls-remote ssh://aether@$HOST/$WS.git"
	mkdir -m 700 "$W/relay-data" "$W/relay-x-data"

	say '## 7. A regional relay: the edge key alone, two keys, two wrong keys, malformed lists, origin/main, and an edge restart'
	say ''
	code_start
	run "curl -s -H 'Aether-Edge-Version: 1' $EDGE/v1/edge   # \"key\" is the edge's public key" sh -c "curl -sS -m 5 -H 'Aether-Edge-Version: 1' '$EDGE/v1/edge'; echo"
	EK=$(printf '%s' "$LAST" | grep -o '"key":"[^"]*"' | head -1 | cut -d'"' -f4)
	[ -n "$EK" ] || fail "no key in the edge's /v1/edge"
	OA=$(pubkey)
	OB=$(pubkey)
	OC=$(pubkey)
	say "[$(ts)] three throwaway Ed25519 public keys from \`openssl genpkey -algorithm ed25519 | openssl pkey -pubout -outform DER | tail -c 32 | base64\`; each private key only passed through that pipe:"
	say "  EDGE_KEY=$EK   (the edge's own, from /v1/edge above)"
	say "  OTHER_A=$OA"
	say "  OTHER_B=$OB"
	say "  OTHER_C=$OC"
	code_end

	say '### 7.1 The relay holds the edge key alone; the edge restarts with --regional-relays naming it'
	say ''
	code_start
	start_relay relay-1 "$EK"
	say "  (that is: aether-edge relay ... --public-key \"\$EDGE_KEY\")"
	run "$RINFO" relay_info
	run "cat logs/relay-1.log" cat "$W/logs/relay-1.log"
	stop "$CUR_EDGE" 60
	EDGE_EXTRA=(--regional-relays "http://$RIP:$RP")
	SRVLINES=$(wc -l <"$W/logs/server.log")
	start_edge edge-r1 "$BIN/aether-edge"
	wait_until 90 enrolled_claimed edge-r1 || fail "the server did not enroll at edge-r1 within 90 s"
	wait_until 30 chosen_since "$SRVLINES" || fail "the server logged no regional choice within 30 s of enrolling"
	wait_until 30 relay_state up || fail "the edge did not report the relay up within 30 s"
	run "grep -E 'serving|regional' logs/edge-r1.log" grep -E 'serving|regional' "$W/logs/edge-r1.log"
	run "tail -n +$((SRVLINES + 1)) logs/server.log | grep -E 'edge:'" sh -c "tail -n +$((SRVLINES + 1)) '$W/logs/server.log' | grep -E 'edge:'"
	run "$RLS" relays_list
	run "aether-server edge status --config \$W/server.conf" srv edge status
	hold rel-1 alice-laptop
	show_held rel-1
	alive "$PID_rel_1" || fail "rel-1 ended at once"
	run "$RMET" relay_metric
	relay_carries 1 || fail "7.1: the relay does not carry rel-1"
	run "$RLS" relays_list
	run "curl -s 127.0.0.1:$MP/metrics | grep -E 'aether_edge_splices'   # the edge's metrics" metric 'splices'
	run "$LSR   # a second relayed connection" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git" || fail "7.1: ls-remote"
	run "$RMET" relay_metric
	stop rel-1 10
	code_end

	say '### 7.2 The relay restarts with two keys: another key first, the edge key second'
	say ''
	code_start
	stop relay-1 30
	start_relay relay-2 "$OA,$EK"
	say "  (that is: aether-edge relay ... --public-key \"\$OTHER_A,\$EDGE_KEY\")"
	run "$RINFO" relay_info
	run "cat logs/relay-2.log" cat "$W/logs/relay-2.log"
	probe_wait
	run "$RLS" relays_list
	relay_state up || fail "7.2: the edge does not report the two-key relay up"
	run "grep regional logs/edge-r1.log" grep regional "$W/logs/edge-r1.log"
	hold rel-2 alice-laptop
	show_held rel-2
	alive "$PID_rel_2" || fail "rel-2 ended at once"
	run "$RMET" relay_metric
	relay_carries 1 || fail "7.2: the relay does not carry rel-2"
	run "$RLS" relays_list
	run "$LSR   # a second relayed connection" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git" || fail "7.2: ls-remote"
	run "$RMET" relay_metric
	stop rel-2 10
	code_end

	say '### 7.3 The relay restarts with two keys, neither the edge'"'"'s'
	say ''
	code_start
	stop relay-2 30
	start_relay relay-3 "$OA,$OB"
	say "  (that is: aether-edge relay ... --public-key \"\$OTHER_A,\$OTHER_B\")"
	run "$RINFO" relay_info
	wait_until 30 relay_state down || fail "7.3: the edge did not report the relay down within 30 s"
	run "$RLS" relays_list
	run "grep regional logs/edge-r1.log" grep regional "$W/logs/edge-r1.log"
	hold rel-3 alice-laptop
	show_held rel-3
	alive "$PID_rel_3" || fail "7.3: rel-3 ended at once"
	run "$RMET" relay_metric
	relay_carries 0 || fail "7.3: the relay carries a connection"
	run "curl -s 127.0.0.1:$MP/metrics | grep -E 'aether_edge_splices'   # the edge's metrics" metric 'splices'
	run "$RLS" relays_list
	run "$LSR   # another connection" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git" || fail "7.3: ls-remote through the edge"
	run "tail -c 300 logs/rel-3.log   # the client printed no relay error" sh -c "tail -c 300 '$W/logs/rel-3.log' | tr -c '[:print:]\n' '.'"
	stop rel-3 10
	code_end

	say '### 7.4 Malformed key lists: the relay refuses to start'
	say ''
	code_start
	refused_relay "aether-edge relay --dev-listen 127.0.0.1:$XP ... --public-key \"\$OTHER_A,\$OTHER_B,\$EDGE_KEY\"   # three keys" "$BIN/aether-edge" "$OA,$OB,$EK"
	refused_relay "aether-edge relay --dev-listen 127.0.0.1:$XP ... --public-key \"\$EDGE_KEY,\$EDGE_KEY\"   # the same key twice" "$BIN/aether-edge" "$EK,$EK"
	refused_relay "aether-edge relay --dev-listen 127.0.0.1:$XP ... --public-key \"\$OTHER_A,<line feed>\$EDGE_KEY\"   # a line break after the comma" "$BIN/aether-edge" "$OA,"$'\n'"$EK"
	code_end

	say '### 7.5 origin/main'"'"'s relay on a two-key value (rollback): it refuses to start'
	say ''
	code_start
	refused_relay "\$MAINBIN/aether-edge relay --dev-listen 127.0.0.1:$XP ... --public-key \"\$OTHER_A,\$EDGE_KEY\"" "$MAINBIN/aether-edge" "$OA,$EK"
	refused_relay "\$MAINBIN/aether-edge relay --dev-listen 127.0.0.1:$XP ... --public-key \"\$EDGE_KEY,\$OTHER_C\"" "$MAINBIN/aether-edge" "$EK,$OC"
	code_end

	say '### 7.6 The edge restarts while the relay (two keys, as in 7.2) carries a connection'
	say ''
	code_start
	stop relay-3 30
	start_relay relay-4 "$OA,$EK"
	say "  (that is: aether-edge relay ... --public-key \"\$OTHER_A,\$EDGE_KEY\")"
	probe_wait
	run "$RLS" relays_list
	relay_state up || fail "7.6: the edge does not report the relay up"
	hold rel-6 alice-laptop
	show_held rel-6
	alive "$PID_rel_6" || fail "7.6: rel-6 ended at once"
	run "$RMET" relay_metric
	relay_carries 1 || fail "7.6: the relay does not carry rel-6"
	SRVLINES=$(wc -l <"$W/logs/server.log")
	T0=$SECONDS
	say "[$(ts)] kill -TERM $PID_edge_r1   # the edge process"
	kill -TERM "$PID_edge_r1"
	wait_until 60 not_alive "$PID_edge_r1"
	stop edge-r1 5
	if alive "$PID_rel_6"; then say "[$(ts)] rel-6 (pid $PID_rel_6) still open after the edge exited, $((SECONDS - T0))s after SIGTERM"; else say "[$(ts)] rel-6 (pid $PID_rel_6) ended before the edge exited"; fi
	run "$RMET   # edge down" relay_metric
	start_edge edge-r2 "$BIN/aether-edge"
	wait_until 90 enrolled_claimed edge-r2 || fail "the server did not enroll at edge-r2 within 90 s"
	say "[$(ts)] server enrolled at edge-r2, $((SECONDS - T0))s after the SIGTERM"
	REL6_END=""
	if wait_until 45 not_alive "$PID_rel_6"; then
		REL6_END=$((SECONDS - T0))
		say "[$(ts)] rel-6 (pid $PID_rel_6) ended, ${REL6_END}s after the SIGTERM to the edge"
	else
		say "[$(ts)] rel-6 (pid $PID_rel_6) still open 45 s after the server enrolled at edge-r2; printf 0000 into its stdin (a git flush: no wants)"
		run "$RMET   # still carried" relay_metric
		printf '0000' >&7
		wait_until 15 not_alive "$PID_rel_6" || fail "7.6: rel-6 did not end after its flush"
	fi
	wait "$PID_rel_6" 2>/dev/null
	say "[$(ts)] rel-6 exit status $?"
	run "tail -c 300 logs/rel-6.log   # the client's side" sh -c "tail -c 300 '$W/logs/rel-6.log' | tr -c '[:print:]\n' '.'"
	run "cat logs/relay-4.log" cat "$W/logs/relay-4.log"
	wait_until 30 chosen_since "$SRVLINES" || fail "7.6: the server logged no regional choice within 30 s"
	run "tail -n +$((SRVLINES + 1)) logs/server.log | grep -E 'edge:'" sh -c "tail -n +$((SRVLINES + 1)) '$W/logs/server.log' | grep -E 'edge:'"
	run "grep -E 'serving|regional' logs/edge-r2.log" grep -E 'serving|regional' "$W/logs/edge-r2.log"
	run "$RMET" relay_metric
	run "$LSR   # a new relayed connection after the edge restart" cfgit alice-laptop ls-remote "ssh://aether@$HOST/$WS.git" || fail "7.6: new connection after the edge restart"
	run "$RMET" relay_metric
	run "$RLS" relays_list
	code_end
fi

# ---------- teardown ----------
say '## Teardown'
say ''
code_start
for name in server edge-2 edge-main edge-r2 relay-4 fakegh; do
	v="PID_${name//-/_}"
	[ -n "${!v:-}" ] && stop "$name" 60
done
exec 7>&-
left=""
for p in "${PIDS[@]}"; do alive "$p" && left="$left $p"; done
say "[$(ts)] processes this run started that still run:${left:- none}"
code_end
say "## Result"
say ''
say "Wall time $((SECONDS))s."
if [ ${#FAILS[@]} -eq 0 ]; then say 'Every step above passed.'; else
	say "Failed steps:"
	for f in "${FAILS[@]}"; do say "- $f"; done
fi
grep -c . "$T" >/dev/null
echo "transcript: $T; run directory: $W; failures: ${#FAILS[@]}"
[ ${#FAILS[@]} -eq 0 ]
