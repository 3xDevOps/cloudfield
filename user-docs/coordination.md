# Work in parallel
As a collaborator, split a feature between two agents and resolve edits to shared files.

Use one **workspace**, the project that holds your repository and tasks.
Each **session** gives an agent its own checkout. A message about a
change leaves the other agent's code untouched.

## Agree on the boundary

1. [Start a session](sessions.md) for the server. Give it the request,
   response and files it owns. Check its task and branch in the dashboard.

   > Implement GET /download. Return a CSV file on success. Own the server
   > code, shared types and server tests. Tell the button session if the
   > response changes.

2. Start a second session in the same workspace. Check that **Home**
   shows both sessions and that their branches differ.

   > Add a download button that saves the CSV from GET /download. Own the
   > interface and its tests. Ask the server session about changes to
   > shared types. Leave those edits to that session.

## Resolve an overlap

1. Open **Home → Overlaps**. If you see **Show everyone**, click it to
   include other people’s sessions. Now **No overlaps** means no two live
   sessions changed the same file in the main repository. Cloudfield
   excludes extra repositories.
2. Select a shared path. Use **Open in Changes** for each session
   and compare the edits. Both agents can keep working during your review.
3. If both edited a shared type, choose **Message the agent** on the
   button session. Ask it to leave that edit to the server session.
   Check both diffs again. Only the server diff should change that type.
   If you can't message an agent, ask its owner to steer it.
4. In **Activity → Filter**, set **Show** to **Agent messages**.
   Check the sender and reply for any change to the agreed response.

## Bring the work together

[Review both changes](review.md) and test them together. Click the button
and check that the downloaded CSV contains the expected rows. Separate
files can still contain incompatible changes.

To share the agreed format with future sessions, save it in
[team memory](../docs/memory.md). Keep credentials and private links out
of shared notes.
