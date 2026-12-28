package assistant

import (
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func memDenied(format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(format, a...)}
}

func memInvalid(format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf(format, a...)}
}

func memConflict(format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(format, a...)}
}

// The memory tools' refusals, R-1 to R-31 of the design, word for word.
func refuseSwitchOff(method string) *protocol.Error {
	return memDenied("%s: the Assistant's memory is not switched on on this server", method)
}

func refuseMemoryOff(why string) *protocol.Error { return memDenied("memory is off: %s", why) }

var (
	refuseNoTurn    = memDenied("memory is written only during a turn; nothing was saved")
	refuseRules     = memInvalid("rules/ cannot be written with the memory tools: a rule is saved only from the member's own words, and changed or retired only by the member in Settings → Rules")
	refuseDecisions = memInvalid("decisions/ is written by the server from records; the memory tools cannot change it")
	refuseLogWrite  = memInvalid("log/ is a view of what happened; it cannot be written")
	refuseTeamWrite = memInvalid("team/ shows the workspace's shared notes, read-only here; propose a team note with cloudfield_memory_add")
	refusePrivate   = memDenied("private/ is read and written only in the member's own conversation, never in a wake turn")
	refuseNoBody    = memInvalid("body is required")
	refuseActive    = memDenied("the member keeps 1000 active entries, the limit; retire some, or ask the member to review them under Keep or remove in Settings → Memory")
	refusePerTurn   = memDenied("one turn writes at most 5 memory entries; save the rest next turn or ask the member which matter")
	refuseNoReason  = memInvalid("reason is required: say why the entry is no longer true")
	refuseLogRead   = memInvalid("log/ is not read by path; search it with cloudfield_my_memory_search")
	refuseTeamRead  = memInvalid("team/ notes are read with cloudfield_memory_search")
)

func refuseFolder(path string) *protocol.Error {
	return memInvalid("path %s: the folder must be one of lessons/, procedures/, context/, promises/, private/", path)
}

func refuseKind(kind, folder string) *protocol.Error {
	return memInvalid("kind %s does not match folder %s/", kind, folder)
}

func refusePath(path string) *protocol.Error {
	return memInvalid("path %s: write folder/slug.md, the slug at most 48 of a-z, 0-9 and -", path)
}

func refuseBodySize(n int) *protocol.Error {
	return memInvalid("body is %d bytes; an entry holds at most 8192 bytes (8 KiB): split it or say less", n)
}

func refuseReasonSize(n int) *protocol.Error { return memInvalid("reason is %d bytes; at most 500", n) }

func refuseBytes(n int) *protocol.Error {
	return memDenied("the member's active entries would hold %d bytes; the limit is 2097152 (2 MiB); retire some, or ask the member to review them under Keep or remove in Settings → Memory", n)
}

func refuseSecret(kind string) *protocol.Error {
	return memDenied("entry refused: it looks like a secret (gitleaks rule %s); memory never holds credentials", kind)
}

func refusePerDay(next time.Time) *protocol.Error {
	return memDenied("the Assistant wrote 50 memory entries in the last 24 hours, the limit; the next is possible after %s", next.UTC().Format(time.RFC3339))
}

func refuseNotRead(path string, version int) *protocol.Error {
	return memConflict("%s already exists at version %d; read it with cloudfield_my_memory_read first, then write the whole new text", path, version)
}

func refuseChanged(path string, read, now int) *protocol.Error {
	return memConflict("%s changed since you read it: you read version %d, it is now version %d; read it again", path, read, now)
}

// lowText is the text a context at level read that keeps it from
// changing or retiring an entry.
func lowText(level protocol.ContextLevel) string {
	if level == protocol.ContextLevelOwn {
		return "from the member's sessions"
	}
	return "from teammates or from outside the team"
}

func refuseLowChange(path string, level protocol.ContextLevel) *protocol.Error {
	return memDenied("this context has read text %s, so it cannot change %s; write a new path and it is kept apart for the member to review", lowText(level), path)
}

func refuseMissing(path string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("no entry at %s; search with cloudfield_my_memory_search", path)}
}

func refuseRetired(path string) *protocol.Error { return memConflict("%s is already retired", path) }

func refuseQuarCap(level protocol.ContextLevel) *protocol.Error {
	return memDenied("50 entries already wait for the member's review, the limit; nothing more is kept from a context that read text %s until they keep or drop some in Settings → Memory", lowText(level))
}

func refuseLowRetire(path string, level protocol.ContextLevel) *protocol.Error {
	return memDenied("this context has read text %s, so it cannot retire %s; ask the member", lowText(level), path)
}

func refuseUndo(path string) *protocol.Error {
	return memConflict("%s changed after this, or the change is more than 24 hours old; open it in Settings → Memory to change it", path)
}

func refuseConnector(method string) *protocol.Error {
	return memDenied("%s: memory is read and written only in the member's own conversation in Cloudfield, never in a turn a connector sent", method)
}

func refuseFlushOther(method string) *protocol.Error {
	return memDenied("%s: only the memory tools run while the conversation is saved before it ends", method)
}
