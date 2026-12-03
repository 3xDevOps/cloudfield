#!/bin/sh
# A3. Runs ON the track A machine as user cf, after a3-install.sh, with
# a3-mockmodel.py and a3-oauthproxy.py copied to ~/a3/ (a3-run.sh does all
# of it): h.sh -u a3-trace.sh <claude|codex|opencode|all>.
# Outside the Cloudfield server; no real login anywhere.
# Runs agent commands under strace in that agent's scratch home
# (~/a3/home-<agent>) and keeps each trace in ~/a3/out/<step>.strace and the
# command's output in ~/a3/out/<step>.out.
#   mock model  127.0.0.1:18080, text answers (a3-mockmodel.py)
#   proxy       127.0.0.1:18081 (a3-oauthproxy.py): answers the vendors'
#               OAuth token endpoints with test tokens, 404 to the rest
# Steps that need no token endpoint use a proxy address that refuses
# (127.0.0.1:9). Nothing leaves the machine. Keys are the literal
# "test-key"; planted logins hold test-access / test-refresh and an expiry
# in the past, so the agent refreshes them against the proxy.
set -u
A=$HOME/a3
O=$A/out
P=$A/proj
M=http://127.0.0.1:18080
X=http://127.0.0.1:18081
mkdir -p "$O" "$P"
[ -d "$P/.git" ] || git -C "$P" init -q
export NO_PROXY=127.0.0.1,localhost no_proxy=127.0.0.1,localhost
export DISABLE_AUTOUPDATER=1
dead() { export HTTPS_PROXY=http://127.0.0.1:9 HTTP_PROXY=http://127.0.0.1:9 https_proxy=http://127.0.0.1:9 http_proxy=http://127.0.0.1:9; }
viaproxy() { export HTTPS_PROXY=$X HTTP_PROXY=$X https_proxy=$X http_proxy=$X; }
dead
if ! curl -s -o /dev/null "$M/v1/models"; then
  nohup python3 -I "$A/mockmodel.py" 18080 "$O/model-requests.log" > "$O/model.err" 2>&1 &
fi
if ! curl -s -o /dev/null "$X/"; then
  nohup python3 -I "$A/oauthproxy.py" 18081 "$A/ca" "$O/proxy-requests.log" > "$O/proxy.err" 2>&1 &
fi
sleep 2

trc() { # step agent command...
  step=$1; agent=$2; shift 2
  echo "== $step $(date -Is): $*" | tee -a "$O/steps.log"
  ( cd "$P" && HOME=$A/home-$agent timeout 120 strace -f -tt -y -s 160 -o "$O/$step.strace" \
      -e trace=open,openat,creat,rename,renameat,renameat2,unlink,unlinkat,mkdir,mkdirat,rmdir,link,linkat,symlink,symlinkat,truncate,ftruncate,write,pwrite64,writev,pwritev,pwritev2,fsync,fdatasync,sync_file_range,flock,fcntl,close,fchmod,fchmodat,chmod,copy_file_range,sendfile,connect \
      "$@" > "$O/$step.out" 2>&1 < "${STDIN:-/dev/null}" )
  echo "   exit=$? trace_lines=$(wc -l < "$O/$step.strace")" | tee -a "$O/steps.log"
}

claude_login() { # plant a fake, expired Claude Code login
  mkdir -p "$A/home-claude/.claude"
  printf '{"claudeAiOauth":{"accessToken":"test-access","refreshToken":"test-refresh","expiresAt":1000,"scopes":["user:inference","user:profile"],"subscriptionType":"pro"}}' > "$A/home-claude/.claude/.credentials.json"
  chmod 600 "$A/home-claude/.claude/.credentials.json"
}

claude_steps() {
  H=$A/home-claude
  ANTHROPIC_API_KEY=test-key ANTHROPIC_BASE_URL=$M trc c1-first-turn claude "$A/bin/claude" -p "hello"
  ANTHROPIC_API_KEY=test-key ANTHROPIC_BASE_URL=$M trc c2-continue claude "$A/bin/claude" -p --continue "again"
  claude_login
  viaproxy
  NODE_EXTRA_CA_CERTS=$A/ca/ca.pem ANTHROPIC_BASE_URL=$M trc c3-refresh claude "$A/bin/claude" -p "hello"
  cp "$H/.claude/.credentials.json" "$O/c3-credentials-after.json" 2>/dev/null
  claude_login
  # Two processes refresh the same expired login at once.
  ( NODE_EXTRA_CA_CERTS=$A/ca/ca.pem ANTHROPIC_BASE_URL=$M trc c4-refresh-twice-a claude "$A/bin/claude" -p "hello" ) & bgpid=$!
  NODE_EXTRA_CA_CERTS=$A/ca/ca.pem ANTHROPIC_BASE_URL=$M trc c4-refresh-twice-b claude "$A/bin/claude" -p "hello"
  wait "$bgpid"
  cp "$H/.claude/.credentials.json" "$O/c4-credentials-after.json" 2>/dev/null
  dead
  trc c5-auth-status claude "$A/bin/claude" auth status
  trc c6-logout claude "$A/bin/claude" auth logout
  ls -la "$H/.claude" > "$O/c6-ls.txt" 2>&1
}

b64url() { base64 -w0 | tr '+/' '-_' | tr -d '='; }

codex_login() { # plant a fake ChatGPT login, last refreshed in 2020
  hdr=$(printf '{"alg":"none","typ":"JWT"}' | b64url)
  pl=$(printf '{"exp":1000,"email":"test@example.invalid","https://api.openai.com/auth":{"chatgpt_plan_type":"plus","chatgpt_account_id":"test-account"}}' | b64url)
  jwt="$hdr.$pl.c2ln"
  printf '{"OPENAI_API_KEY":null,"tokens":{"id_token":"%s","access_token":"%s","refresh_token":"test-refresh","account_id":"test-account"},"last_refresh":"2020-01-01T00:00:00Z"}' "$jwt" "$jwt" > "$A/home-codex/.codex/auth.json"
  chmod 600 "$A/home-codex/.codex/auth.json"
}

codex_steps() {
  H=$A/home-codex
  mkdir -p "$H/.codex"
  printf 'openai_base_url = "%s/v1"\nmodel = "mock-model"\ncheck_for_update_on_startup = false\n\n[projects."%s"]\ntrust_level = "trusted"\n' "$M" "$P" > "$H/.codex/config.toml"
  echo test-key > "$O/key.txt"
  STDIN=$O/key.txt trc x1-login-apikey codex "$A/bin/codex" login --with-api-key
  cp "$H/.codex/auth.json" "$O/x1-auth-after.json"
  trc x2-exec codex "$A/bin/codex" exec --skip-git-repo-check "hello"
  trc x3-resume codex "$A/bin/codex" exec --skip-git-repo-check resume --last "again"
  codex_login
  cp "$H/.codex/auth.json" "$O/x4-auth-before.json"
  viaproxy
  CODEX_REFRESH_TOKEN_URL_OVERRIDE=$X/oauth/token SSL_CERT_FILE=$A/ca/ca.pem trc x4-refresh codex "$A/bin/codex" exec --skip-git-repo-check "hello"
  cp "$H/.codex/auth.json" "$O/x4-auth-after.json" 2>/dev/null
  codex_login
  ( CODEX_REFRESH_TOKEN_URL_OVERRIDE=$X/oauth/token SSL_CERT_FILE=$A/ca/ca.pem trc x5-refresh-twice-a codex "$A/bin/codex" exec --skip-git-repo-check "hello" ) & bgpid=$!
  CODEX_REFRESH_TOKEN_URL_OVERRIDE=$X/oauth/token SSL_CERT_FILE=$A/ca/ca.pem trc x5-refresh-twice-b codex "$A/bin/codex" exec --skip-git-repo-check "hello"
  wait "$bgpid"
  cp "$H/.codex/auth.json" "$O/x5-auth-after.json" 2>/dev/null
  dead
  trc x6-logout codex "$A/bin/codex" logout
  ls -la "$H/.codex" > "$O/x6-ls.txt" 2>&1
}

opencode_steps() {
  H=$A/home-opencode
  mkdir -p "$H/.config/opencode"
  printf '{"$schema":"https://opencode.ai/config.json","autoupdate":false,"share":"disabled","model":"anthropic/mock-model","provider":{"anthropic":{"options":{"baseURL":"%s/v1","apiKey":"test-key"},"models":{"mock-model":{"name":"mock"}}}}}' "$M" > "$H/.config/opencode/opencode.json"
  trc o1-first-run opencode "$A/bin/opencode" run "hello"
  trc o2-continue opencode "$A/bin/opencode" run --continue "again"
  trc o3-auth-list opencode "$A/bin/opencode" auth list
  "$A/bin/opencode" auth login --help > "$O/o-auth-login-help.txt" 2>&1
  ls -laR "$H/.local/share/opencode" > "$O/o-ls.txt" 2>&1
  # A fake, expired ChatGPT login for OpenCode's built-in OpenAI OAuth; the
  # refresh goes to auth.openai.com, which the proxy answers.
  printf '{"$schema":"https://opencode.ai/config.json","autoupdate":false,"share":"disabled","model":"openai/gpt-5.4"}' > "$H/.config/opencode/opencode.json"
  viaproxy
  opencode_login
  NODE_EXTRA_CA_CERTS=$A/ca/ca.pem trc o4-refresh opencode "$A/bin/opencode" run "hello"
  cp "$H/.local/share/opencode/auth.json" "$O/o4-auth-after.json" 2>/dev/null
  opencode_login
  ( NODE_EXTRA_CA_CERTS=$A/ca/ca.pem trc o5-refresh-twice-a opencode "$A/bin/opencode" run "hello" ) & bgpid=$!
  NODE_EXTRA_CA_CERTS=$A/ca/ca.pem trc o5-refresh-twice-b opencode "$A/bin/opencode" run "hello"
  wait "$bgpid"
  cp "$H/.local/share/opencode/auth.json" "$O/o5-auth-after.json" 2>/dev/null
  dead
  trc o6-logout opencode "$A/bin/opencode" auth logout
}

opencode_login() {
  printf '{"openai":{"type":"oauth","refresh":"test-refresh","access":"test-access","expires":1000,"accountId":"test-account"}}' > "$A/home-opencode/.local/share/opencode/auth.json"
  chmod 600 "$A/home-opencode/.local/share/opencode/auth.json"
}

case "${1:-all}" in
claude) claude_steps ;;
codex) codex_steps ;;
opencode) opencode_steps ;;
all) claude_steps; codex_steps; opencode_steps ;;
esac
echo A3-TRACE-DONE
