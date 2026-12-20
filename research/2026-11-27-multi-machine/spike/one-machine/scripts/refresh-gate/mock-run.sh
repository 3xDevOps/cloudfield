#!/bin/sh
# A4, the mechanics with no real login. Runs ON the track A machine as user
# cf after a3-install.sh, outside the Cloudfield server (plain processes, no
# lock needed), with this directory and ../a3-mockmodel.py,
# ../a3-oauthproxy.py copied to ~/a4/ (mock-fetch.sh in the sandbox does all
# of it): sh ~/a4/mock-run.sh <claude|codex> <contend|cut|rotate>
# Two processes of the real agent CLI share one scratch home with a fake,
# expired login; the local proxy holds every token request 3 s (the
# refresh window) and answers with test tokens; nothing leaves the machine.
#   contend  no cut: what two refreshes of one login at once do
#   cut      cut-at-window.sh runs the hook the moment the window opens:
#            the proxy then closes the requests it holds with no answer
#            (CUT_CMD touches <ca>/cut), healed 5 s later
#   rotate   as contend, with the proxy refusing a refresh token presented
#            a second time (a model of a rotating vendor, not a measurement)
# Then check-login.py, and process C with the window closed must answer.
# Results: ~/a4/out/<agent>-<scenario>/.
set -u
agent=$1; scen=$2
A=$HOME/a4
B=$HOME/a3/bin
H=$A/home-$agent-$scen
O=$A/out/$agent-$scen
P=$A/proj
CA=$A/ca
M=http://127.0.0.1:18080
X=http://127.0.0.1:18081
rm -rf "$H" "$O"
mkdir -p "$H" "$O" "$P" "$CA"
[ -d "$P/.git" ] || git -C "$P" init -q
now() { date +%s.%N; }
log() { echo "$(now) $*" >> "$O/events.log"; }
for port in 18080 18081; do
  pid=$(ss -ltnp "sport = :$port" 2>/dev/null | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | head -1)
  [ -n "$pid" ] && kill "$pid"
done
sleep 0.5
rm -f "$CA/cut" "$CA/rotate"
echo 3 > "$CA/delay"
[ "$scen" = rotate ] && touch "$CA/rotate"
nohup python3 -I "$A/a3-mockmodel.py" 18080 "$O/model-requests.log" > "$O/model.err" 2>&1 &
nohup python3 -I "$A/a3-oauthproxy.py" 18081 "$CA" "$O/proxy-requests.log" > "$O/proxy.err" 2>&1 &
sleep 2
export NO_PROXY=127.0.0.1,localhost no_proxy=127.0.0.1,localhost DISABLE_AUTOUPDATER=1
export HTTPS_PROXY=$X HTTP_PROXY=$X https_proxy=$X http_proxy=$X
export HOME=$H

case $agent in
claude)
  mkdir -p "$H/.claude"
  printf '{"claudeAiOauth":{"accessToken":"test-access","refreshToken":"test-refresh","expiresAt":%s,"scopes":["user:inference","user:profile"],"subscriptionType":"pro"}}' "$(( $(date +%s) * 1000 + 3600000 ))" > "$H/.claude/.credentials.json"
  chmod 600 "$H/.claude/.credentials.json"
  run() { ( cd "$P" && NODE_EXTRA_CA_CERTS=$CA/ca.pem ANTHROPIC_BASE_URL=$M timeout 120 "$B/claude" -p "hello" ) ; } ;;
codex)
  mkdir -p "$H/.codex"
  printf 'openai_base_url = "%s/v1"\nmodel = "mock-model"\ncheck_for_update_on_startup = false\n' "$M" > "$H/.codex/config.toml"
  b64url() { base64 -w0 | tr '+/' '-_' | tr -d '='; }
  jwt="$(printf '{"alg":"none","typ":"JWT"}' | b64url).$(printf '{"exp":%s,"email":"test@example.invalid","https://api.openai.com/auth":{"chatgpt_plan_type":"plus","chatgpt_account_id":"test-account"}}' "$(( $(date +%s) + 3600 ))" | b64url).c2ln"
  printf '{"OPENAI_API_KEY":null,"tokens":{"id_token":"%s","access_token":"%s","refresh_token":"test-refresh","account_id":"test-account"},"last_refresh":"%s"}' "$jwt" "$jwt" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$H/.codex/auth.json"
  chmod 600 "$H/.codex/auth.json"
  export TRIGGER_CMD="grep -q 'for refresh token' '$O/proxy-requests.log'"
  run() { ( cd "$P" && CODEX_REFRESH_TOKEN_URL_OVERRIDE=$X/oauth/token SSL_CERT_FILE=$CA/ca.pem timeout 120 "$B/codex" exec --skip-git-repo-check "hello" ) ; } ;;
esac
# The login above is valid for an hour; force-window.py makes it due now,
# as the real gate does.
python3 -I "$A/force-window.py" "$agent" "$H" >> "$O/events.log"
before=$(python3 -I "$A/check-login.py" "$agent" "$H" | tee "$O/login-before.txt" | sed -n 's/.*sha256 \([0-9a-f]*\).*/\1/p')
if [ "$scen" = cut ]; then
  CUT_CMD="touch '$CA/cut'" HEAL_CMD="rm -f '$CA/cut'" CUT_SECONDS=5 sh "$A/cut-at-window.sh" "$agent" "$H" "$O/cut.log" &
  cutter=$!
fi
log "start A and B"
( run > "$O/A.out" 2>&1; echo "$(now) A exit=$?" >> "$O/events.log" ) &
a=$!
( run > "$O/B.out" 2>&1; echo "$(now) B exit=$?" >> "$O/events.log" ) &
b=$!
wait "$a"
wait "$b"
[ "$scen" = cut ] && wait "$cutter"
python3 -I "$A/check-login.py" "$agent" "$H" "$before" > "$O/login-after.txt"
echo "check exit=$?" >> "$O/login-after.txt"
cp "$H/$( [ "$agent" = claude ] && echo .claude/.credentials.json || echo .codex/auth.json )" "$O/login-after.json" 2>/dev/null
rm -f "$CA/cut"
echo 0 > "$CA/delay"
log "start C (window closed)"
run > "$O/C.out" 2>&1
log "C exit=$?"
python3 -I "$A/check-login.py" "$agent" "$H" "$before" > "$O/login-after-C.txt"
for port in 18080 18081; do
  pid=$(ss -ltnp "sport = :$port" 2>/dev/null | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | head -1)
  [ -n "$pid" ] && kill "$pid"
done
echo "MOCK-RUN-DONE $agent $scen"
