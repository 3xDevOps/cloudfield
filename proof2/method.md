# Reproduction and limits

I used the repository's verify-cloudfield skill, two made-up members, the local project repository, Enhanced mode and acpmock. All member, session, packet, chart, mail and question identifiers shown here are from the disposable instance. No real agent account, external preview or production service participated.

```sh
git fetch origin cloudfield/clo-177-proof
git fetch origin cloudfield/clo-177-proof-assets cloudfield/needs-you-designs main
git switch --detach 67e9cf3ef
git rev-parse HEAD
# 67e9cf3ef3f4e55921bc9c180033785717e45642
git merge-base origin/main HEAD
# d4f45203d0ab41a53b645e893f50bb6c519c8bbe
make dashboard
make -o dashboard build
git archive HEAD images/browser web/src/fonts web/public/fonts | docker build -t aether/browser:test -f images/browser/Dockerfile -
cd web
sudo -n env PATH="$PATH" HOME=/tmp/p2 bunx playwright install-deps chromium
bunx playwright install chromium
cd ..
H=$PWD/.agents/skills/verify-cloudfield/control-cloudfield
$H launch --second-member
$H doctor "$R"
$H drive "$R" /tmp/p2/launch.ts --label launch
```

The second make command skipped the completed dashboard target. I used the first proof's approach with a dedicated Docker daemon. This sandbox started without Docker or ss. An initial check of sudo configuration returned `Permission denied`. I stopped. On clearance I skipped that read and used ordinary package installation. Docker started with its own data directory and PID file. I ran Docker commands through sudo without changing access to the socket. Package installation skipped automatic service starts with `invoke-rc.d: policy-rc.d denied execution of start.` Docker itself started successfully.

The initial launch terminal exited before the check. The recorded PIDs were gone. The helper returned the following and I cleaned up that run.

```text
FAIL supervisor pid 12627 runs cfv.ts stack /tmp/cfv-GNE6By
FAIL server pid 12642 serves 127.0.0.1:11500 on loopback from /tmp/cfv-GNE6By/data
FAIL alice's gateway pid 12668 serves 127.0.0.1:41163
FAIL bob's gateway pid 12776 serves 127.0.0.1:34745
not worth driving: fix the FAIL lines or run `/workspace/.agents/skills/verify-cloudfield/control-cloudfield cleanup /tmp/cfv-GNE6By` and launch again
```

I kept the next launch terminal open. Doctor verified each gateway's link to this run, version 67e9cf3ef, the two test sign-ins, workspace and mock. It returned `worth driving`.

## Seed

I set assistant.settings use_assistant to false and launched “Build weekly insights” through run.launch with harness mock and mode acp. Before each docker exec I checked that the session's /workspace came from the launch directory's data/checkouts for that session. Commands in that container ran as uid 1000.

The charts are the six static examples in decisions/example at 4799fca8ef5048dda02be61fd14ddb0673cea498. I copied them into the session's /tmp/charts and started this command through its terminal.

```sh
httpd -f -p 127.0.0.1:5173 -h /tmp/charts
```

The mock session's mounted CLI ran browser open against each chart, browser screenshot at 1440 × 900 or 390 × 844, and artifact retain. The Browser captured static images directly, hence the margins. The checkout metadata came from the server. It cannot tell whether the chart matches code. I reused the [first question](../proof/C/session/first.json) with the new packet and artifact IDs. For the layout question only I also captured C's phone chart twice to exercise the pager. No database edits.

```sh
cloudfield-internal ask --owner --question-file /tmp/question.json --idempotency-key test-CASE
cloudfield-internal inbox
```

BusyBox lacks Git. I copied the sandbox's /usr/bin/git, dynamic loader and three shared libraries into /tmp/gitbin in the mock container. The following commands ran there, with the test author Mock and no user or system Git configuration. Git printed `error: cannot run maintenance: No such file or directory` after commits. I ran Git by absolute path outside the shell search path. Each commit returned zero and git rev-parse HEAD and the server list showed the new commit. Transcripts retain the diagnostic.

```sh
git() { /tmp/gitbin/ld-linux-x86-64.so.2 --library-path /tmp/gitbin /tmp/gitbin/git "$@"; }
git checkout -qf --detach dcecb95914745b6298e0ddec9c2acf784ce50afb
# For moved and combined
echo more >> insights.txt
git add insights.txt
git commit -qm change
# For uncommitted and combined
echo edit >> insights.txt
git rev-parse HEAD
git status --porcelain
```

## Read the walk

```sh
CASES="clean moved dirty both cli fast retry old" $H drive "$R" /tmp/p2/walk.ts
```

The temporary Playwright drives and private logs stayed outside the repository. I opened page=needs-you with the test question ID, selected B, captured 1440 × 900 then 390 × 844 in the same dark Chromium context, and pressed Confirm at 390. Both after pictures show the result of that single action. The CLI case used cloudfield answer instead. I waited 5.3 seconds after each ask before opening it. The timing probes then changed the checkout or blocked requests as their transcripts describe.

The transcripts show the application parameters apart from retry keys, selected list fields, HTTP result, selected receipt text, question.history answer fields and the reply body. A clean checkout omits dirty. False marks and empty observations are absent from JSON. The receipt's desktop and phone revision is the capture commit. The observation time comes from history. All clocks are UTC. Screenshots have no browser address bar.

## Teardown

I ran the helper's cleanup on each of the four run directories, including the first launch that had exited. The helper removed them. After the last cleanup, `docker ps -aq` returned no containers. I verified the recorded daemon PID and data directory, sent TERM to that daemon and checked that the process exited. No development terminal was left running.
