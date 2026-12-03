#!/bin/bash
# proof.sh <worktree> <label>: pull request #1469's steps on a private server built from <worktree>.
set -u
WT=$1 LABEL=$2
export WT TRANSCRIPT=/tmp/proof/transcript-$LABEL.txt PATH=$HOME/.bun/bin:$PATH
: >"$TRANSCRIPT"
H=$WT/.agents/skills/verify-cloudfield/control-cloudfield
A=/tmp/proof/as.sh
note() { printf '# %s\n' "$*" | tee -a "$TRANSCRIPT"; }
limits() { note "docker inspect aether-run-$1: $(docker inspect -f 'NanoCpus={{.HostConfig.NanoCpus}} Memory={{.HostConfig.Memory}} PidsLimit={{.HostConfig.PidsLimit}}' "aether-run-$1")"; }
drive() { "$H" drive "$RUN" "$@" >>/tmp/proof/drive-$LABEL.log 2>&1; echo "drive $* exit $?" >>/tmp/proof/drive-$LABEL.log; }

for u in bob sue; do sudo -n rm -rf "/home/$u/.config" "/home/$u/.ssh"; done
launch=$(cd /tmp && "$H" launch 2>&1)
echo "$launch" >/tmp/proof/launch-$LABEL.log
RUN=$(echo "$launch" | awk '$1=="run"{print $2}')
ADDR=$(echo "$launch" | awk '$1=="server"{print $2}')
export RUN
[ -n "$RUN" ] && [ -n "$ADDR" ] || { echo "launch failed"; exit 1; }
echo "RUN=$RUN" >/tmp/proof/run-$LABEL.env

note "Private server built from $(git -C "$WT" rev-parse --short HEAD) ($LABEL), started in this sandbox on $ADDR."
note "sam is its first member (super admin), signed in with an SSH key through the dashboard gateway."
note "bob and sue are Unix users of this sandbox who sign in with their own SSH keys and an invite code from sam."
$A sam version
code=$($A sam invite --ttl 3600 --workspace project | sed -n 2p)
$A bob link "$ADDR" --invite "$code" --name bob
code=$($A sam invite --ttl 3600 --workspace project | sed -n 2p)
$A sue link "$ADDR" --invite "$code" --name sue
SUE=$($A sue status | awk '$1=="member"{print $3}' | tr -d '(),')
$A sam member role "$SUE" super_admin

note "Dashboard, as sam: Settings → Server → Session limits set to 1 CPU, 1 GiB memory, 512 processes and saved;"
note "then New session 'big build' on agent mock with Resource limits 2 CPUs, 2 GiB, 1024 processes (screenshots: $LABEL-setup)."
drive /tmp/proof/setup-launch.ts --label "$LABEL-setup"
EV=$(ls -d /tmp/cloudfield-verify-evidence-$(id -u)/$(basename "$RUN")/$LABEL-setup-desktop* | tail -1)
S=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["S"]["id"])' "$EV/values.json")
[ -n "$S" ] || { echo "no session S"; exit 1; }
$A sam member list

note "Step 1. Session S = $S, launched by sam above the server's limits."
$A sam sessions --all
limits "$S"

note "Step 2. sam hands S to bob."
$A sam handoff "$S" bob
note "Second views: the session list as sam and as bob, and S's container."
$A sam sessions --all
$A bob sessions --all
limits "$S"

if [ "$LABEL" != main ]; then
	note "Step 2 in the dashboard, as sam: S → More → Hand off… → Hand off to bob (screenshots: $LABEL-handoff, desktop and phone)."
	drive /tmp/proof/handoff-dash.ts --label $LABEL-handoff
	drive /tmp/proof/handoff-dash.ts --label $LABEL-handoff --viewport phone
	$A sam sessions --all
fi
if [ "$LABEL" = pr ]; then

	note "Step 3a. sam launches T with no limits of its own (it gets the server's), then hands it to bob."
	T=$($A sam session "small fix" --agent mock --no-wait | grep -o 'session run-[a-z0-9]*' | head -1 | awk '{print $2}')
	for _ in $(seq 60); do docker inspect "aether-run-$T" >/dev/null 2>&1 && break; sleep 2; done
	limits "$T"
	$A sam handoff "$T" bob
	$A bob sessions --all

	note "Step 3b. sam hands S to sue, a super admin."
	$A sam handoff "$S" sue
	$A sue sessions --all
	$A sam sessions --all
	limits "$S"
fi
echo "done $LABEL RUN=$RUN"
