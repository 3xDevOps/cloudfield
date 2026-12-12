# One-time permission answers

The verify-cloudfield skill ran [#2626 at b0cf6840c](https://github.com/3xDevOps/cloudfield/commit/b0cf6840ce9403b0618810b6f9d974c970de004f) on a private instance with two made-up members, the real CLI, gateway and server, and scripted adapters in Docker. The mock requested simulated commands. The CLI excerpts use placeholders for disposable IDs and quote multiword arguments.

## CLI transcript

The first Enhanced request waited. One manual answer also covered the second request in the same session. The Background session finished without a manual answer. Neither left a pending permission request.

```text
$ cloudfield session "ask permission twice" --agent claude --mode enhanced --no-wait
session <enhanced> running
[exit 0]

$ cloudfield sessions <enhanced>
status     Needs you
pending    permission <request>
  cloudfield answer <enhanced> <request> allow    # Allow
  cloudfield answer <enhanced> <request> allow --always    # Allow, and every later request to use a tool in this session and every subsession under it
  cloudfield answer <enhanced> <request> reject    # Reject
[exit 0]

$ cloudfield answer <enhanced> <request> allow --always
session <enhanced> permission <request>: answered allow (Allow)
[exit 0]

$ cloudfield logs <enhanced>
request answered: rm -rf build
assistant: permission: allowpermission: allow
request answered: rm -rf build
[exit 0]

$ cloudfield session "Round invoice totals to cents and keep the tests passing." --agent omp --mode background --no-wait
session <background> running
[exit 0]

$ cloudfield logs <background>
tool completed: npm test (exit 0)
request answered: npm test
[exit 0]
```

## Recorded options

The [scripted adapter](https://github.com/3xDevOps/cloudfield/blob/b0cf6840ce9403b0618810b6f9d974c970de004f/internal/acphost/acpmock/acpmock.go#L563-L566) offered `allow-always` first, then `allow`, then `reject`. The first option creates a persistent rule. The second allows one request. The following fields come from answered requests in the two test sessions’ item logs. Every answer selected the second option. The second Enhanced request records the saved session choice.

```text
Enhanced {"title": "rm -rf build", "status": "answered", "answer": "allow"}
Enhanced {"title": "rm -rf build", "status": "answered", "answer": "allow", "auto.from": "session"}
Background {"title": "npm test", "status": "answered", "answer": "allow"}
```

The first Background attempt used the exact-match phrase `ask permission`. With appended session instructions the mock replied `pong` and sent no tool request. The successful run above used its invoice scenario, which accepts appended instructions. No product code changed between attempts.
