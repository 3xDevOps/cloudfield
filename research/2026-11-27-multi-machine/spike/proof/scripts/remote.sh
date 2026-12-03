#!/bin/sh
# Runs ON the test server machine as user cf (who has sudo and the linked
# client), started by the sandbox-side scripts beside this file through
# unit.sh. Never run it by hand on another machine.
#   remote.sh baseline            main build: sessions W (working), S (asleep),
#                                 C1 and C2 (closed), drive, 3 timed restarts
#   remote.sh update <branch>     fetch and build <branch>, copy the database
#                                 with the server stopped, install, timed start,
#                                 3 timed restarts
#   remote.sh drive <label>       check W, S, C1 as left; new launch, sleep,
#                                 wake, close; reopen C1
#   remote.sh restore             database copy and main binaries back, start
# Output: ~/verify/out/<step>/ (fetched by the sandbox scripts). State shared
# between steps: /var/lib/aether/verify/ (root) and ~/verify/ids/.
set -u
step=${1:?step}
shift
V=/var/lib/aether/verify
SRC=/var/lib/aether/build/cloudfield
IDS=$HOME/verify/ids
DB=/var/lib/aether/aether.db
export PATH=$PATH:/usr/local/go/bin
mkdir -p "$IDS" "$HOME/verify/out"
now() { date +%s.%N; }
log() { echo "$(date -Is) $*" | tee -a "$O/steps.log"; }
id() { cat "$IDS/$1"; }
line() { cloudfield sessions 2>&1 | grep "^$(id "$1") "; }
q() { sudo sqlite3 -readonly "$DB" "$@"; }
fail=0
finish() { # tag: log the step's end; a failed wait or timing makes the step fail
  if [ "$fail" = 0 ]; then log "$1"; else log "$1-FAILED: a wait or a timing above did not complete (see TIMEOUT and NOT-FOUND lines)"; exit 1; fi
}

launch() { # name agent mode task
  out=$(cloudfield session "$4" --agent "$2" --mode "$3" 2>&1)
  echo "$out" >> "$O/launch.txt"
  echo "$out" | sed -n 's/^session \(run-[a-z0-9]*\).*/\1/p' | head -1 > "$IDS/$1"
  log "launched $1 $(id "$1") agent=$2 mode=$3 task=$4"
}

wait_line() { # name pattern seconds
  i=0
  while [ "$i" -lt "$3" ]; do
    if line "$1" | grep -q -- "$2"; then log "$1 matches [$2] after ${i}s: $(line "$1" | tr -s ' ' | cut -c1-80)"; return 0; fi
    sleep 5; i=$((i + 5))
  done
  log "TIMEOUT $1 did not match [$2] in ${3}s: $(line "$1" | tr -s ' ' | cut -c1-80)"
  fail=1
  return 1
}

snap() { # tag
  d=$O/$1
  mkdir -p "$d"
  sudo cloudfield-server status > "$d/server-status.txt" 2>&1
  cloudfield sessions > "$d/sessions.txt" 2>&1
  for n in W S C1 C2 N; do
    [ -s "$IDS/$n" ] && { echo "== $n"; cloudfield sessions "$(id "$n")" 2>&1; } >> "$d/session-details.txt"
  done
  {
    echo "schema_version $(q 'select max(version) from schema_migrations')"
    echo "rows per version, last 3: $(q 'select version, count(*) from schema_migrations group by version order by version desc limit 3' | tr '\n' ' ')"
    echo "== .schema runs (machine/vm_generation lines)"
    q '.schema runs' | grep -n -i 'machine\|vm_generation' || echo "(none in CREATE TABLE text)"
    echo "== pragma table_info(runs), last 4 columns"
    q 'pragma table_info(runs)' | tail -4
    echo "== .schema visible_runs"
    q '.schema visible_runs'
    echo "== pragma table_info(visible_runs), last 4 columns"
    q 'pragma table_info(visible_runs)' | tail -4
    echo "== select count(*) from runs where machine <> '' or vm_generation <> 0"
    q "select count(*) from runs where machine <> '' or vm_generation <> 0" 2>&1
    echo "== select count(*) from visible_runs where machine <> '' or vm_generation <> 0"
    q "select count(*) from visible_runs where machine <> '' or vm_generation <> 0" 2>&1
    echo "== runs (id, status, machine, vm_generation) of this proof's sessions"
    for n in W S C1 C2 N; do
      [ -s "$IDS/$n" ] || continue
      echo "$n $(q "select id, status, machine, vm_generation from runs where id = '$(id "$n")'" 2>&1)"
    done
    echo "== runs by status"
    q 'select status, count(*) from runs group by status'
  } > "$d/db.txt" 2>&1
  q '.schema runs' > "$d/schema-runs.sql" 2>&1
  q 'pragma table_info(runs)' > "$d/table-info-runs.txt" 2>&1
  q 'pragma table_info(visible_runs)' > "$d/table-info-visible_runs.txt" 2>&1
  sha256sum /usr/local/bin/aether-server /usr/local/bin/aether > "$d/binaries.txt"
  log "snapshot $1"
}

timed() { # label verb
  t0=$(now)
  sudo systemctl "$2" aether-server
  i=0
  until timeout 5 cloudfield sessions > /dev/null 2>&1; do sleep 0.1; i=$((i + 1)); [ "$i" -gt 1200 ] && break; done
  t1=$(now)
  [ "$i" -le 1200 ] || { fail=1; echo "$1 $2 NO-ANSWER: the client got no answer in 120 s" | tee -a "$HOME/verify/out/timings.txt"; }
  rec=""
  i=0
  while [ -z "$rec" ] && [ "$i" -lt 600 ]; do
    rec=$(sudo journalctl -u aether-server --since "@${t0%.*}" -o short-unix --no-pager | grep 'recovery: sessions done' | tail -1)
    [ -n "$rec" ] || sleep 0.2
    i=$((i + 1))
  done
  [ -n "$rec" ] || { fail=1; echo "$1 $2 NO-RECOVERY: no 'recovery: sessions done' line in 120 s" | tee -a "$HOME/verify/out/timings.txt"; }
  t2=${rec%% *}
  took=$(echo "$rec" | sed -n 's/.*took=\([^ ]*\).*/\1/p')
  printf '%s %s client_answers=%.2fs recovery_done=%.2fs recovery_took=%s\n' "$1" "$2" \
    "$(echo "$t1 - $t0" | bc)" "$(echo "${t2:-$t0} - $t0" | bc)" "${took:-NOT-FOUND}" | tee -a "$HOME/verify/out/timings.txt"
}

journal() { # file since-epoch
  sudo journalctl -u aether-server --since "@$2" --no-pager -o short-iso > "$O/$1.log"
  sudo journalctl -u aether-server --since "@$2" --no-pager -o cat | grep -E ' (WARN|ERROR) ' > "$O/$1.warnings.log"
  sed -E 's/^[0-9/]+ [0-9:]+ //; s/run-[a-z0-9]{10}/run-<id>/g; s/managed-[0-9a-f]+/managed-<id>/g; s/[0-9]+(\.[0-9]+)?(ms|s|µs)/<d>/g' "$O/$1.warnings.log" | sort -u > "$O/$1.warnings.norm"
}

case $step in
baseline)
  rm -rf "$HOME/verify/out" "$IDS"; mkdir -p "$HOME/verify/out" "$IDS"
  O=$HOME/verify/out/baseline; mkdir -p "$O"
  start=$(date +%s); echo "$start" > "$HOME/verify/out/baseline.since"
  command -v sqlite3 > /dev/null || sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -qq sqlite3 > /dev/null
  want=${1:-}
  if [ -n "$want" ] && [ "$(sudo git -C "$SRC" rev-parse HEAD)" != "$want" ]; then
    sudo git -C "$SRC" fetch -q origin main
    sudo git -C "$SRC" checkout -q --detach "$want"
    sudo env PATH="$PATH" HOME=/root GOCACHE=/var/lib/aether/build/gocache GOMODCACHE=/var/lib/aether/build/gomod CGO_ENABLED=0 \
      sh -c "cd $SRC && go build -o dist/ ./cmd/aether-server ./cmd/aether" > "$O/build.txt" 2>&1 || { log "MAIN BUILD FAILED"; exit 1; }
    sudo systemctl stop aether-server
    sudo install -m 0755 "$SRC/dist/aether-server" /usr/local/bin/aether-server
    sudo install -m 0755 "$SRC/dist/aether" /usr/local/bin/aether
    sudo systemctl start aether-server
    i=0; until timeout 5 cloudfield sessions > /dev/null 2>&1; do sleep 1; i=$((i + 1)); [ "$i" -gt 120 ] && break; done
    log "rebuilt and installed main at $want"
  fi
  sudo mkdir -p "$V/main-bin"
  sudo cp /usr/local/bin/aether-server /usr/local/bin/aether "$V/main-bin/"
  sudo git -C "$SRC" rev-parse HEAD | sudo tee "$V/main-commit" > "$O/main-commit.txt"
  log "main build: commit $(cat "$O/main-commit.txt"), binaries saved to $V/main-bin"
  launch W fake standard "ticks 5400"
  launch S claude enhanced "demo"
  launch C1 claude enhanced "demo"
  launch C2 claude enhanced "demo"
  wait_line W Working 120
  for n in C1 C2; do
    i=0; while line "$n" | grep -q 'Working\|Starting\|Queued\|Provisioning' && [ "$i" -lt 120 ]; do sleep 5; i=$((i + 5)); done
    cloudfield close "$(id "$n")" --outcome abandoned --force >> "$O/close.txt" 2>&1
    log "closed $n: $(tail -1 "$O/close.txt")"
  done
  wait_line C1 Closed 60; wait_line C2 Closed 60
  log "reopen C2 on main: $(cloudfield reopen "$(id C2)" 2>&1 | tr '\n' ' ')"
  sleep 10
  log "C2 after reopen: $(line C2 | tr -s ' ' | cut -c1-80)"
  cloudfield close "$(id C2)" --outcome abandoned --force >> "$O/close.txt" 2>&1
  wait_line C2 Closed 60
  sh "$0" drive main-drive || { fail=1; log "the main-build drive failed (see out/main-drive/steps.log)"; }
  O=$HOME/verify/out/baseline
  wait_line S '(asleep)' 600
  snap before-restarts
  for k in 1 2 3; do timed "main-restart-$k" restart; sleep 20; done
  wait_line W Working 5; wait_line S '(asleep)' 5
  snap after-restarts
  journal journal-main "$start"
  finish BASELINE-DONE
  ;;
update)
  branch=${1:?branch}
  O=$HOME/verify/out/update; mkdir -p "$O"
  start=$(date +%s); echo "$start" > "$HOME/verify/out/update.since"
  sudo git -C "$SRC" fetch -q origin "$branch"
  sudo git -C "$SRC" checkout -q --detach FETCH_HEAD
  head=$(sudo git -C "$SRC" rev-parse HEAD); main=$(sudo cat "$V/main-commit")
  log "branch $branch at $head; main build was $main"
  sudo git -C "$SRC" diff --stat "$main" "$head" > "$O/diffstat.txt"
  sudo env PATH="$PATH" HOME=/root GOCACHE=/var/lib/aether/build/gocache GOMODCACHE=/var/lib/aether/build/gomod CGO_ENABLED=0 \
    sh -c "cd $SRC && go build -o dist/ ./cmd/aether-server ./cmd/aether" > "$O/build.txt" 2>&1 || { log "BUILD FAILED"; cat "$O/build.txt"; exit 1; }
  sudo sha256sum "$SRC/dist/aether-server" "$SRC/dist/aether" "$V/main-bin/aether-server" "$V/main-bin/aether" | tee "$O/built.txt"
  snap before-update
  sudo systemctl stop aether-server
  sudo rm -rf "$V/db-main"; sudo mkdir -p "$V/db-main"
  sudo sh -c "cp -a $DB* $V/db-main/"
  sudo ls -l "$V/db-main" > "$O/db-copy.txt"
  log "server stopped; database copied: $(tr '\n' ' ' < "$O/db-copy.txt")"
  sudo install -m 0755 "$SRC/dist/aether-server" /usr/local/bin/aether-server
  if sudo cmp -s "$SRC/dist/aether" "$V/main-bin/aether"; then
    log "client binary identical to main's; not replaced"
  else
    sudo install -m 0755 "$SRC/dist/aether" /usr/local/bin/aether
    log "client binary differs from main's; replaced"
  fi
  timed branch-first-start start
  sudo journalctl -u aether-server --since "@$start" --no-pager -o short-iso | grep -i 'migrat' > "$O/migration-lines.txt"
  sleep 20
  for k in 1 2 3; do timed "branch-restart-$k" restart; sleep 20; done
  snap after-update
  finish UPDATE-DONE
  ;;
drive)
  label=${1:?label}
  O=$HOME/verify/out/$label; mkdir -p "$O"
  if [ "$label" != main-drive ]; then
    snap before-drive
    w=$(id W)
    a=$(cloudfield ssh "$w" 'tail -1 /workspace/ticks.log' 2>&1); sleep 5; b=$(cloudfield ssh "$w" 'tail -1 /workspace/ticks.log' 2>&1)
    log "W working: $(line W | tr -s ' ' | cut -c1-40); ticks.log last line then [$a] 5 s later [$b]"
    timeout 8 cloudfield logs "$w" > "$O/W-logs-tail.txt" 2>&1; tail -3 "$O/W-logs-tail.txt" > "$O/W-logs-last3.txt"
    wait_line S '(asleep)' 5
    log "wake S: $(cloudfield resume "$(id S)" 2>&1 | tr '\n' ' ')"
    i=0; while line S | grep -q '(asleep)' && [ "$i" -lt 120 ]; do sleep 2; i=$((i + 2)); done
    log "S after wake: $(line S | tr -s ' ' | cut -c1-60); ssh: $(timeout 60 cloudfield ssh "$(id S)" 'echo awake' 2>&1)"
    wait_line C1 Closed 5
    log "reopen C1: $(cloudfield reopen "$(id C1)" 2>&1 | tr '\n' ' ')"
    sleep 10
    log "C1 after reopen: $(line C1 | tr -s ' ' | cut -c1-80)"
    cloudfield close "$(id C1)" --outcome abandoned --force >> "$O/close.txt" 2>&1
    wait_line C1 Closed 60
  fi
  launch N claude enhanced "demo"
  i=0; while line N | grep -q 'Working\|Starting\|Queued\|Provisioning' && [ "$i" -lt 180 ]; do sleep 5; i=$((i + 5)); done
  log "N turn ended: $(line N | tr -s ' ' | cut -c1-60)"
  timeout 8 cloudfield logs "$(id N)" > "$O/N-logs.txt" 2>&1
  wait_line N '(asleep)' 600
  cloudfield sessions "$(id N)" > "$O/N-asleep.txt" 2>&1
  log "wake N: $(cloudfield resume "$(id N)" 2>&1 | tr '\n' ' ')"
  i=0; while line N | grep -q '(asleep)' && [ "$i" -lt 120 ]; do sleep 2; i=$((i + 2)); done
  log "N after wake (${i}s): $(line N | tr -s ' ' | cut -c1-60); ssh: $(timeout 60 cloudfield ssh "$(id N)" 'echo awake' 2>&1)"
  cloudfield close "$(id N)" --outcome abandoned --force >> "$O/close.txt" 2>&1
  wait_line N Closed 60
  snap after-drive
  [ "$label" != main-drive ] && journal journal-branch "$(cat "$HOME/verify/out/update.since")"
  finish DRIVE-DONE
  ;;
restore)
  O=$HOME/verify/out/restore; mkdir -p "$O"
  sudo test -s "$V/db-main/aether.db" -a -x "$V/main-bin/aether-server" || { log "no database copy or main binaries under $V"; exit 1; }
  sudo systemctl stop aether-server
  sudo sh -c "rm -f $DB $DB-wal $DB-shm && cp -a $V/db-main/* /var/lib/aether/"
  sudo install -m 0755 "$V/main-bin/aether-server" /usr/local/bin/aether-server
  sudo install -m 0755 "$V/main-bin/aether" /usr/local/bin/aether
  sudo git -C "$SRC" checkout -q --detach "$(sudo cat "$V/main-commit")"
  log "database copy and main binaries restored; source at $(sudo git -C "$SRC" rev-parse HEAD)"
  timed restore-start start
  sleep 10
  snap after-restore
  log "active: $(systemctl is-active aether-server)"
  finish RESTORE-DONE
  ;;
esac
