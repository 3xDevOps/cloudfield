# Work in parallel

Give each agent a separate task in the same workspace. They can see
where their work overlaps and send each other messages. Each session
works on its own branch.

## Agree on the boundary

Suppose you’re adding a download button. Before you start, agree on
what the button will request and what the server will return. Include
that agreement in both tasks.

Start [one session](sessions.md) for the server.

> Implement the download endpoint and test the response. Own the server
> code. Tell the teammate working on the button if the response changes.

Start another for the interface.

> Add the download button. Own the interface and its tests. Coordinate
> with the server session before changing anything in the shared API types.

Each agent starts with its own copy of the code. A message about a new
endpoint won’t put that endpoint on the other branch.

## Resolve an overlap

When two sessions edit the same file in their main project, the **Board**
shows a warning. Open the warning to see the files. The agents can still
work while you decide what to do.

If both changed a shared type, pick one agent to finish that edit.
Tell the other to leave the file alone and explain which change to keep.
In **Activity**, set **Show** to **Agent messages** to read what the
agents told each other.

## Bring the work together

[Review each change](review.md). Test the two changes together before
shipping them. Ask one agent to record the agreed response format in
[team memory](../docs/memory.md), the notes other sessions can search
in this workspace. Leave out credentials and private links.
