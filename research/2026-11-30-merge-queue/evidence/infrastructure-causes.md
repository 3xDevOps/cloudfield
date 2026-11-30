# The four infrastructure causes still open, and the smallest change for each

Each failed one queue run in the window. Nothing here is built: every change
below is a retry or touches a workflow, and waits for a yes. Status of the
intermittent tests is in `intermittent-tests.md`.

| cause | run | where it fails | smallest change | touches | worth it |
| --- | --- | --- | --- | --- | --- |
| `apt-get update` inside the test's own `docker build` got a 520 from `security.ubuntu.com` | 46244807477 | `internal/runtime/docker_home_integration_test.go:28`: the test's Dockerfile rewrites only `archive.ubuntu.com` to the mirror list, so the security source has no fallback | send the security source through the same mirror list (#1362). A retry does nothing: apt already retries 3 times by default and never retries a 520 (#1361, closed) | a test file | yes: the same build also hung for 30 minutes in run 46240268086 (cause not established), and #1273 and #1319 fixed this class everywhere else |
| pull of the standard image from `ghcr.io` timed out | 46131427063 | `internal/vmimage/source.go:35`: one pull, its error wrapped | retry the pull once in `TestKVMStandardImageRunsDocker`'s setup, not in the product | a test file; it is a retry | no: seen once, and the VM tests run only when a change can affect VMs |
| electron-builder's download answered 500 in `aether gui build` | 46271965543 | the `aether gui build` step of `suite / release-build`; the log does not name the URL | cache electron-builder's download directory between runs | `.github/workflows/ci-suite.yml` | no: seen once; a cache also needs a key that follows the electron version |
| `oven-sh/setup-bun@v2` crashed in the .NET runtime on windows-arm64 | 46106535359 | the action, before any repository code | none in the repository short of retrying the step | `.github/workflows/ci-suite.yml` | no: seen once, in a third-party action |

One intermittent test has no fix without a longer limit:
`internal/coordtransport`
`TestCallRetriesSentRequestOnlyWhenRepeatable/inbox_read` (run 46177298594,
Windows). Something stalled 3 seconds between the client's dial and its
read seeing the dropped connection; 3 seconds is the product's own deadline
for an inbox read that does not wait (`callMargin`, `client.go:29`), and a
call that runs out its own deadline is not retried by design
(`retry.go:43-48`). The only change that avoids it gives the test's inbox
read a `wait_seconds`, which lengthens the limit and tests a different
case. Where the stall was is not established. Seen once.
