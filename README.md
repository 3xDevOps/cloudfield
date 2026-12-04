# Workflow patches for the owner

Changes under `.github/workflows/` that sessions cannot push. Each file's
header says what it adds, when to apply it and how to check it.

- `01-android-release-asset.patch`: publish `cloudfield-android.apk`. On main as #1803; removed.
- `02-cloudfield-image-names.patch`: publish the session images under `cloudfield-*` names. Applies to main at b867cd8a8; needs the package steps in its header.
- `03-systemd-harness-job.patch`: run the systemd harness in the merge queue and the nightly run, not required yet. Apply only after #1923 merges.
