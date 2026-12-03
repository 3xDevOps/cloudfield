#!/bin/bash
# proof.sh <worktree> <label>: issue #1351's steps on a private server built from <worktree>.
set -u
WT=$1 LABEL=$2 KEY=k-proof-1351
export WT TRANSCRIPT=/tmp/proof/transcript-$LABEL.txt
: >"$TRANSCRIPT"
H=$WT/.agents/skills/verify-cloudfield/control-cloudfield
A=/tmp/proof/as.sh
note() { printf '# %s\n' "$*" | tee -a "$TRANSCRIPT"; }
drive() {
	"$H" drive "$RUN" /tmp/proof/board.ts --label "$LABEL-$1" >>/tmp/proof/drive-$LABEL.log 2>&1
	"$H" drive "$RUN" /tmp/proof/board.ts --label "$LABEL-$1" --viewport phone >>/tmp/proof/drive-$LABEL.log 2>&1
}

launch=$(cd /tmp && "$H" launch 2>&1)
echo "$launch" >/tmp/proof/launch-$LABEL.log
RUN=$(echo "$launch" | awk '$1=="run"{print $2}')
ADDR=$(echo "$launch" | awk '$1=="server"{print $2}')
ADMIN=$(echo "$launch" | awk '$1=="member"{print $3}')
export RUN
[ -n "$RUN" ] && [ -n "$ADDR" ] && [ -n "$ADMIN" ] || { echo "launch failed"; exit 1; }
echo "RUN=$RUN" >/tmp/proof/run-$LABEL.env

note "Private server built from $(git -C "$WT" rev-parse --short HEAD) ($LABEL), started in this sandbox by verify-cloudfield on $ADDR."
note "Its first member, admin ($ADMIN), signed in with an SSH key through the dashboard gateway."
note "tina signs in as a tailnet user: a stub of tailscaled's LocalAPI on /var/run/tailscale/tailscaled.sock answers WhoIs"
note "with tina@example.test for connections from the Unix user tina and 404 for every other one. It stands in for a"
note "tailnet sign-in because a merge refuses two members that both hold an SSH key (internal/store/merge.go:383)."
$A admin version
$A tina link "$ADDR" --name tina
TINA=$(grep -o 'aether member approve mem-[a-z0-9]*' "$TRANSCRIPT" | tail -1 | awk '{print $4}')
$A admin member approve "$TINA"
$A admin workspace grant project "$TINA"
note "setup, as verify-cloudfield does for admin: copy the run's mock agent into tina's home on the server"
/tmp/proof/tina-agent.sh "$RUN" "$TINA"
$A tina agent add mock --standard acp-mock --background acp-mock --acp acp-mock

note "Step 1. No room: a root process locks 6.6 GiB of the sandbox's 8.4 GiB, so available memory is under the"
note "server's floor (max(2 GiB, total/10)) plus a start's 512 MiB (internal/scheduler/capacity.go:291)."
sudo python3 -I /tmp/proof/hold-memory.py 6.6 >/tmp/proof/hold-$LABEL.log 2>&1 &
until grep -q holding /tmp/proof/hold-$LABEL.log; do sleep 1; done
note "$(free -m | awk 'NR==1{print "free -m:" $0} NR==2{print "        " $0}' | tr '\n' ' ')"
lout=/tmp/proof/launch-out-$LABEL.txt
: >"$lout"
chmod 666 "$lout"
sudo -u tina env -i HOME=/home/tina PATH=/usr/bin:/bin sh -c 'cd /home/tina && exec "$@"' sh "$WT/dist/aether" \
	session "task X: add a health check" --agent mock --idempotency-key "$KEY" >"$lout" 2>&1 </dev/null &
lpid=$!
until grep -q 'insufficient host memory headroom' "$lout"; do sleep 1; done
note "tina's launch below runs in a second terminal; it is waiting now. Release the memory:"
sudo pkill -f '^python3 -I /tmp/proof/hold-memory.py'
note "$(free -m | awk 'NR==2{print "free -m:  " $0}')"
wait "$lpid"
code=$?
{
	echo "tina\$ cloudfield session 'task X: add a health check' --agent mock --idempotency-key $KEY"
	cat "$lout"
	printf '[exit %d]\n\n' "$code"
} | tee -a "$TRANSCRIPT"
S=$(grep -o 'session run-[a-z0-9]*' "$lout" | tail -1 | awk '{print $2}')
$A tina sessions --all
note "A merge waits for the members' own sessions to end and their sandboxes to go, so tina stops and closes session $S."
$A tina kill "$S"
for _ in $(seq 120); do docker ps -a --format '{{.Names}}' | grep -q "^aether-run-$S\$" || break; sleep 1; done
$A tina close "$S" --outcome abandoned
note "session containers in docker ps -a: $(docker ps -a --format '{{.Names}}' | grep '^aether-run-run-' | tr '\n' ' ')"

note "Step 2. Merge tina into admin."
$A admin member merge start
CODE=$(grep -o 'merge code [A-Z0-9-]*' "$TRANSCRIPT" | tail -1 | awk '{print $3}')
$A tina member merge "$CODE" --keep "$ADMIN" --yes
$A admin member merge accept --keep-admin --yes
$A admin member list

note "Step 3. admin launches a different task under the same key."
timeout 180 $A admin session "task Y: rename the config file" --agent mock --idempotency-key "$KEY"
$A admin sessions --all
drive after-step3

note "Step 4. admin sends tina's request under the same key."
timeout 180 $A admin session "task X: add a health check" --agent mock --idempotency-key "$KEY"
$A admin sessions --all
note "session containers in docker ps -a: $(docker ps -a --format '{{.Names}}' | grep '^aether-run-run-' | tr '\n' ' ')"
drive after-step4
echo "done $LABEL RUN=$RUN"
