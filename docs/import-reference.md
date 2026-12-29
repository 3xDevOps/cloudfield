# Check a Cloudfield import
Before importing a readable export, use the preview to see what will change and why items might be skipped.

1. Replace `FILE` with the export path and run `cfd import FILE --dry-run`.
2. Check each workspace, path and action. Stop if a name looks wrong.
   Compare workspace IDs when names look alike.
3. Review scripts and agent files before accepting them. Follow the
   [import steps](privacy.md#portable-export) to apply the plan.

## Read the preview

Each item takes one line. Quoted text can include `\\` for a backslash,
`\"` for a quote and escapes such as `\u000a` for a newline or `\u00a0` for
a nonbreaking space. The CLI escapes invisible characters. Different
letters and combining accents can still look alike.

| Result | What to check |
| --- | --- |
| `would add` | The destination and text. Imported notes get a new ID and time. Preferences keep their on/off state. |
| `would skip` | Look for a duplicate or a match to a removed, replaced or invalidated note. Note matching ignores case and spacing. |
| `would leave out` | Read the reason. A secret scan can flag an item without showing its text. |
| `left alone` | This server does not read that section. Nothing from it is imported. |
| `would write` or `would replace` | Check the path and size. A recipe marked `not run` is saved without running it. |

The secret scan also checks workspace names, note kinds and scopes.
A flagged item shows its position and reason without revealing its text.
The server skips a recipe if the client does not confirm its previewed
SHA-256. Review the preview again before retrying.

To pin an imported personal note again, use
`cfd memory pin --workspace <id> --me <note-id>` with the new IDs.
Review the saved recipe before running `bash ~/.cloudfield/environment.sh`
in `cfd terminal` and saving the environment with `cfd env save`.

## Files and limits

New agent files use mode `0644` and new recipes use `0755`. Identical files
are skipped. To replace a different file, stop editing and use
`cfd import FILE --overwrite`. This keeps its mode and refuses binary or
invalid UTF-8 targets. A concurrent save after the final check can be lost.

| Limit | Maximum |
| --- | ---: |
| Export file | 4 MiB |
| Entries per file section | 53,773 preferences, 27,413 notes or 22,795 files |
| Saved preferences per member | 200, each up to 500 characters |
| Note text | 1,024 bytes |
| Recipe or individual agent file | 256 KiB |

You need push access to add notes. The server rejects the whole file
for an unsupported version, invalid UTF-8, an unpaired UTF-16 surrogate,
duplicate keys, unexpected fields in recognized items, repeated agent
files, disallowed paths or a recipe or agent file that fails its SHA-256
check. If validation fails, export the data again.
