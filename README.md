# Workflow patches for the owner

Changes under `.github/workflows/` that sessions cannot push. Each file's
header says what it adds, when to apply it and how to check it.

- `01-android-release-asset.patch`: publish `cloudfield-android.apk`. On main as #1803; removed.
- `02-cloudfield-image-names.patch`: publish the session images under `cloudfield-*` names. On main as #1804; removed.
- `03-systemd-harness-job.patch`: run the systemd harness on the push to main and the nightly run, not required yet. re-made against main 50f8c2f55; condition met (#1923 merged as 0aee639fb); waits for the liaison's release.
