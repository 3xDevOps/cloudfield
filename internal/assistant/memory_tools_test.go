package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const write = protocol.MethodAssistantMyMemoryWrite

func TestAnExcerptStartsBeforeItsQueryWordWhateverItsLetters(t *testing.T) {
	for _, c := range []struct{ name, text, query, want string }{
		{"one-byte letters", strings.Repeat("a", 3000) + " Needle", "nEEdle", "…" + strings.Repeat("a", 511) + " Needle"},
		{"Latin excerpt A", strings.Repeat("Ⱥ", 2000) + " Needle", "needle", "…" + strings.Repeat("Ⱥ", 255) + " Needle"},
		{"Latin excerpt B", strings.Repeat("İ", 2000) + " Needle", "needle", "…" + strings.Repeat("İ", 255) + " Needle"},
		{"mixed case query", strings.Repeat("Ⱥ", 2000) + " ȺB", "Ⱥb", "…" + strings.Repeat("Ⱥ", 255) + " ȺB"},
		{"no query word", strings.Repeat("Ⱥ", 2000), "needle", strings.Repeat("Ⱥ", 1024) + "…"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := excerpt(c.text, c.query); got != c.want {
				t.Errorf("excerpt = %q, want %q", got, c.want)
			}
		})
	}
}

func TestExcerptKeepsWholeLetters(t *testing.T) {
	text := "aİ" + strings.Repeat("Ⱥ", 999) + " needle " + strings.Repeat("Ⱥ", 2000)
	want := "…" + strings.Repeat("Ⱥ", 255) + " needle " + strings.Repeat("Ⱥ", 764) + "…"
	if got := excerpt(text, "needle"); got != want {
		t.Errorf("excerpt = %q, want %q", got, want)
	}
}

func TestAnExcerptOfBytesOutsideUTF8(t *testing.T) {
	text := strings.Repeat("\x80", maxExcerptBytes+1) + " tail"
	if got, want := excerpt(text, "needle"), "…"; got != want {
		t.Errorf("excerpt = %q, want %q", got, want)
	}
}

func TestMemoryRefusalTexts(t *testing.T) {
	for _, c := range []struct {
		got  *protocol.Error
		code int
		want string
	}{
		{refuseSwitchOff(write), protocol.CodeDenied, "assistant.my_memory.write: the Assistant's memory is not switched on on this server"},
		{refuseMemoryOff("the member turned preferences off in Settings"), protocol.CodeDenied, "memory is off: the member turned preferences off in Settings"},
		{refuseMemoryOff("this is a temporary conversation"), protocol.CodeDenied, "memory is off: this is a temporary conversation"},
		{refuseNoTurn, protocol.CodeDenied, "memory is written only during a turn; nothing was saved"},
		{refuseRules, protocol.CodeInvalidParams, "rules/ cannot be written with the memory tools: a rule is saved only from the member's own words, and changed or retired only by the member in Settings → Rules"},
		{refuseDecisions, protocol.CodeInvalidParams, "decisions/ is written by the server from records; the memory tools cannot change it"},
		{refuseLogWrite, protocol.CodeInvalidParams, "log/ is a view of what happened; it cannot be written"},
		{refuseTeamWrite, protocol.CodeInvalidParams, "team/ shows the workspace's shared notes, read-only here; propose a team note with cloudfield_memory_add"},
		{refuseFolder("notes/x.md"), protocol.CodeInvalidParams, "path notes/x.md: the folder must be one of lessons/, procedures/, context/, promises/, private/"},
		{refusePrivate, protocol.CodeDenied, "private/ is read and written only in the member's own conversation, never in a wake turn"},
		{refuseKind("lesson", "procedures"), protocol.CodeInvalidParams, "kind lesson does not match folder procedures/"},
		{refusePath("lessons/Bad.md"), protocol.CodeInvalidParams, "path lessons/Bad.md: write folder/slug.md, the slug at most 48 of a-z, 0-9 and -"},
		{refuseNoBody, protocol.CodeInvalidParams, "body is required"},
		{refuseBodySize(9000), protocol.CodeInvalidParams, "body is 9000 bytes; an entry holds at most 8192 bytes (8 KiB): split it or say less"},
		{refuseReasonSize(501), protocol.CodeInvalidParams, "reason is 501 bytes; at most 500"},
		{refuseActive, protocol.CodeDenied, "the member keeps 1000 active entries, the limit; retire some, or ask the member to review them under Keep or remove in Settings → Memory"},
		{refuseBytes(2097160), protocol.CodeDenied, "the member's active entries would hold 2097160 bytes; the limit is 2097152 (2 MiB); retire some, or ask the member to review them under Keep or remove in Settings → Memory"},
		{refuseSecret("generic-api-key"), protocol.CodeDenied, "entry refused: it looks like a secret (gitleaks rule generic-api-key); memory never holds credentials"},
		{refusePerTurn, protocol.CodeDenied, "one turn writes at most 5 memory entries; save the rest next turn or ask the member which matter"},
		{refusePerDay(time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)), protocol.CodeDenied, "the Assistant wrote 50 memory entries in the last 24 hours, the limit; the next is possible after 2026-12-16T09:00:00Z"},
		{refuseNotRead("lessons/a.md", 2), protocol.CodeConflict, "lessons/a.md already exists at version 2; read it with cloudfield_my_memory_read first, then write the whole new text"},
		{refuseChanged("lessons/a.md", 2, 3), protocol.CodeConflict, "lessons/a.md changed since you read it: you read version 2, it is now version 3; read it again"},
		{refuseLowChange("lessons/a.md", protocol.ContextLevelTeam), protocol.CodeDenied, "this context has read text from teammates or from outside the team, so it cannot change lessons/a.md; write a new path and it is kept apart for the member to review"},
		{refuseLowChange("lessons/a.md", protocol.ContextLevelOwn), protocol.CodeDenied, "this context has read text from the member's sessions, so it cannot change lessons/a.md; write a new path and it is kept apart for the member to review"},
		{refuseQuarCap(protocol.ContextLevelTeam), protocol.CodeDenied, "50 entries already wait for the member's review, the limit; nothing more is kept from a context that read text from teammates or from outside the team until they keep or drop some in Settings → Memory"},
		{refuseQuarCap(protocol.ContextLevelOwn), protocol.CodeDenied, "50 entries already wait for the member's review, the limit; nothing more is kept from a context that read text from the member's sessions until they keep or drop some in Settings → Memory"},
		{refuseNoReason, protocol.CodeInvalidParams, "reason is required: say why the entry is no longer true"},
		{refuseMissing("lessons/a.md"), protocol.CodeNotFound, "no entry at lessons/a.md; search with cloudfield_my_memory_search"},
		{refuseRetired("lessons/a.md"), protocol.CodeConflict, "lessons/a.md is already retired"},
		{refuseLowRetire("lessons/a.md", protocol.ContextLevelTeam), protocol.CodeDenied, "this context has read text from teammates or from outside the team, so it cannot retire lessons/a.md; ask the member"},
		{refuseLowRetire("lessons/a.md", protocol.ContextLevelOwn), protocol.CodeDenied, "this context has read text from the member's sessions, so it cannot retire lessons/a.md; ask the member"},
		{refuseLogRead, protocol.CodeInvalidParams, "log/ is not read by path; search it with cloudfield_my_memory_search"},
		{refuseTeamRead, protocol.CodeInvalidParams, "team/ notes are read with cloudfield_memory_search"},
		{refuseUndo("lessons/a.md"), protocol.CodeConflict, "lessons/a.md changed after this, or the change is more than 24 hours old; open it in Settings → Memory to change it"},
		{refuseConnector(write), protocol.CodeDenied, "assistant.my_memory.write: memory is read and written only in the member's own conversation in Cloudfield, never in a turn a connector sent"},
		{refuseFlushOther("run.launch"), protocol.CodeDenied, "run.launch: only the memory tools run while the conversation is saved before it ends"},
	} {
		if c.got.Code != c.code || c.got.Message != c.want {
			t.Errorf("got [%d] %q\nwant [%d] %q", c.got.Code, c.got.Message, c.code, c.want)
		}
	}
}

// One input failing two adjacent checks gets the earlier refusal.
func TestMemoryWriteChecksInOrder(t *testing.T) {
	huge := strings.Repeat("x", memstore.MaxBody+1)
	for _, c := range []struct {
		name  string
		setup func(f *memFixture)
		path  string
		kind  string
		body  string
		want  *protocol.Error
	}{
		{"1 switch before 2 temporary", func(f *memFixture) {
			f.svc.cfg.Memory = false
			_ = f.db.SetAssistantTemporary(f.t.Context(), f.a.m.id, true)
		}, "lessons/a.md", "lesson", "x", refuseSwitchOff(write)},
		{"2 temporary before 3 folder", func(f *memFixture) {
			_ = f.db.SetAssistantTemporary(f.t.Context(), f.a.m.id, true)
		}, "rules/a.md", "rule", "x", refuseMemoryOff("this is a temporary conversation")},
		{"3 folder before 4 size", nil, "rules/a.md", "rule", huge, refuseRules},
		{"4 size before 5 secret", nil, "lessons/a.md", "lesson", huge + " " + genericSecretLine, refuseBodySize(len(huge) + 1 + len(genericSecretLine))},
		{"5 secret before 6 rate", func(f *memFixture) { f.store.day[f.a.m.id] = 50 }, "lessons/a.md", "lesson", genericSecretLine, nil},
		{"6 rate before 7 version", func(f *memFixture) {
			f.a.mustWrite("lessons/a.md", "lesson", "first")
			f.a.m.mem.read = map[string]int{}
			f.store.day[f.a.m.id] = 50
		}, "lessons/a.md", "lesson", "second", nil},
		{"7 version before 8 quarantine", func(f *memFixture) {
			f.a.mustWrite("lessons/a.md", "lesson", "first")
			f.a.m.mem.read = map[string]int{}
			f.a.setLevel(protocol.ContextLevelTeam)
		}, "lessons/a.md", "lesson", "second", refuseNotRead("lessons/a.md", 1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newMemFixture(t)
			if c.setup != nil {
				c.setup(f)
			}
			_, perr := f.a.write(c.path, c.kind, c.body)
			want := c.want
			switch {
			case strings.HasPrefix(c.name, "5"):
				if perr == nil || perr.Code != protocol.CodeDenied || !strings.HasPrefix(perr.Message, "entry refused: it looks like a secret") {
					t.Fatalf("write = %v, want the secret refusal", perr)
				}
				return
			case strings.HasPrefix(c.name, "6"):
				if perr == nil || !strings.HasPrefix(perr.Message, "the Assistant wrote 50 memory entries") {
					t.Fatalf("write = %v, want the daily limit", perr)
				}
				return
			}
			refused(t, "write", perr, want)
		})
	}
}

const genericSecretLine = `api_key = "QmFzZTY0c2VjcmV0LWNsb3VkZmllbGQtdGVzdC00Mg=="`

func TestMemoryToolsRefusedWhileMemoryOffOrTemporary(t *testing.T) {
	f := newMemFixture(t)
	if err := f.db.SetAssistantTemporary(t.Context(), f.a.m.id, true); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{protocol.MethodAssistantMyMemorySearch, protocol.MethodAssistantMyMemoryRead, write, protocol.MethodAssistantMyMemoryRetire} {
		_, perr := f.a.call(method, map[string]string{"path": "lessons/a.md", "kind": "lesson", "body": "x", "query": "x", "reason": "x"})
		refused(t, method+" in a temporary conversation", perr, refuseMemoryOff("this is a temporary conversation"))
	}
	if err := f.db.SetAssistantTemporary(t.Context(), f.a.m.id, false); err != nil {
		t.Fatal(err)
	}
	if err := f.db.PutAssistantSettings(t.Context(), f.a.m.id, store.AssistantSettings{PreferencesEnabled: false}); err != nil {
		t.Fatal(err)
	}
	_, perr := f.a.write("lessons/a.md", "lesson", "x")
	refused(t, "write with preferences off", perr, refuseMemoryOff("the member turned preferences off in Settings"))
	if f.store.puts != 0 {
		t.Errorf("%d writes reached the store", f.store.puts)
	}
}

func TestMemoryWakeIgnoresTheTemporarySwitch(t *testing.T) {
	f := newMemFixture(t)
	if err := f.db.SetAssistantTemporary(t.Context(), f.a.m.id, true); err != nil {
		t.Fatal(err)
	}
	f.a.level.inWake, f.a.level.wake = true, "wake-1"
	f.a.endTurn()
	res := f.a.mustWrite("lessons/a.md", "lesson", "a lesson from a wake")
	e := f.store.entries[res.ID]
	if e.SourceKind != memstore.SourceWake || e.SourceRef != "wake-1" {
		t.Errorf("source = %s, want wake:wake-1", e.Source())
	}
	if err := f.db.PutAssistantSettings(t.Context(), f.a.m.id, store.AssistantSettings{PreferencesEnabled: false}); err != nil {
		t.Fatal(err)
	}
	_, perr := f.a.write("lessons/b.md", "lesson", "x")
	refused(t, "wake write with preferences off", perr, refuseMemoryOff("the member turned preferences off in Settings"))
}

func TestMemoryWriteOutsideATurnIsRefused(t *testing.T) {
	f := newMemFixture(t)
	f.a.endTurn()
	_, perr := f.a.write("lessons/a.md", "lesson", "x")
	refused(t, "write with no turn", perr, refuseNoTurn)
}

func TestMemoryWriteRefusedOnRulesDecisionsLogTeam(t *testing.T) {
	f := newMemFixture(t)
	for path, want := range map[string]*protocol.Error{
		"rules/ask-first.md":   refuseRules,
		"decisions/a.md":       refuseDecisions,
		"log/2026-12-14.md":    refuseLogWrite,
		"team/ws-shop/note.md": refuseTeamWrite,
		"notes/a.md":           refuseFolder("notes/a.md"),
	} {
		_, perr := f.a.write(path, "lesson", "x")
		refused(t, "write "+path, perr, want)
	}
	_, perr := f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "rules/ask-first.md", Reason: "no longer true"})
	refused(t, "retire rules/", perr, refuseRules)
	if f.store.puts != 0 {
		t.Errorf("%d writes reached the store", f.store.puts)
	}
}

func TestMemoryWriteKindMustMatchFolder(t *testing.T) {
	f := newMemFixture(t)
	_, perr := f.a.write("procedures/release.md", "lesson", "x")
	refused(t, "lesson in procedures/", perr, refuseKind("lesson", "procedures"))
	_, perr = f.a.write("lessons/Bad Slug.md", "lesson", "x")
	refused(t, "bad slug", perr, refusePath("lessons/Bad Slug.md"))
}

func TestMemoryWriteFiveATurnFiftyADay(t *testing.T) {
	f := newMemFixture(t)
	for i := range 5 {
		f.a.mustWrite("lessons/l"+string(rune('a'+i))+".md", "lesson", "lesson")
	}
	_, perr := f.a.write("lessons/lf.md", "lesson", "lesson")
	refused(t, "sixth write in a turn", perr, refusePerTurn)
	f.a.say(2)
	f.a.mustWrite("lessons/lf.md", "lesson", "lesson")
	f.store.day[f.a.m.id] = 50 - 6
	f.store.dayAt = time.Now().Add(-23 * time.Hour).Truncate(time.Second)
	f.a.say(3)
	_, perr = f.a.write("lessons/lg.md", "lesson", "lesson")
	refused(t, "write at 50 a day", perr, refusePerDay(f.store.dayAt.Add(24*time.Hour)))
	// Another member's writes count only for them.
	f.b.mustWrite("lessons/lg.md", "lesson", "lesson")
}

func TestMemoryLimitsCountOnlyTheMembersOwn(t *testing.T) {
	f := newMemFixture(t)
	f.store.extra[f.a.m.id] = memstore.Counts{Quarantined: 50}
	f.store.day[f.a.m.id] = 50
	f.a.setLevel(protocol.ContextLevelOutside)
	f.b.setLevel(protocol.ContextLevelOutside)
	if res := f.b.mustWrite("lessons/a.md", "lesson", "x"); res.State != string(memstore.StateQuarantined) {
		t.Errorf("member-b's write is %s", res.State)
	}
}

func TestMemoryWriteRefusedAtEntryAndByteLimits(t *testing.T) {
	f := newMemFixture(t)
	f.store.extra[f.a.m.id] = memstore.Counts{Active: 1000}
	_, perr := f.a.write("lessons/a.md", "lesson", "x")
	refused(t, "at 1000 active", perr, refuseActive)
	f.store.extra[f.a.m.id] = memstore.Counts{ActiveBytes: memstore.MaxActiveBytes - 2}
	_, perr = f.a.write("lessons/a.md", "lesson", "xyz")
	refused(t, "past 2 MiB", perr, refuseBytes(memstore.MaxActiveBytes+1))
	_, perr = f.a.write("lessons/a.md", "lesson", " \n ")
	refused(t, "empty body", perr, refuseNoBody)
	f.store.extra[f.a.m.id] = memstore.Counts{}
	f.a.mustWrite("lessons/b.md", "lesson", "abc")
	f.store.extra[f.a.m.id] = memstore.Counts{Active: 999, ActiveBytes: memstore.MaxActiveBytes - 3}
	if _, perr = f.a.write("lessons/b.md", "lesson", "xyz"); perr != nil {
		t.Fatalf("an update at both limits that adds no entry and no bytes = %v", perr)
	}
	_, perr = f.a.call(write, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson", Body: "x", Reason: strings.Repeat("r", 501)})
	refused(t, "long reason", perr, refuseReasonSize(501))
}

func TestMemoryWriteRefusesSecrets(t *testing.T) {
	f := newMemFixture(t)
	for name, p := range map[string]protocol.AssistantMyMemoryWriteParams{
		"body":   {Path: "lessons/a.md", Kind: "lesson", Body: genericSecretLine},
		"reason": {Path: "lessons/a.md", Kind: "lesson", Body: "x", Reason: genericSecretLine},
	} {
		_, perr := f.a.call(write, p)
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.HasPrefix(perr.Message, "entry refused: it looks like a secret (gitleaks rule ") {
			t.Errorf("secret in %s = %v", name, perr)
		}
	}
	if err := secretIn("lessons/a.md", "x", genericSecretLine); err == nil {
		t.Error("a secret in the last text passed the scan")
	}
	if f.store.puts != 0 {
		t.Errorf("%d writes reached the store", f.store.puts)
	}
}

func TestMemoryWriteNeedsTheVersionRead(t *testing.T) {
	f := newMemFixture(t)
	f.a.mustWrite("lessons/a.md", "lesson", "first")
	f.a.say(2)
	// The context that wrote it may change it again.
	res := f.a.mustWrite("lessons/a.md", "lesson", "second")
	if res.Version != 2 || res.Created {
		t.Fatalf("update = %+v", res)
	}
	f.a.m.mem.read = map[string]int{}
	_, perr := f.a.write("lessons/a.md", "lesson", "third")
	refused(t, "write unread", perr, refuseNotRead("lessons/a.md", 2))
	if _, perr = f.a.read("lessons/a.md"); perr != nil {
		t.Fatal(perr)
	}
	// Someone else changed it since.
	e := f.store.entries[res.ID]
	e.Version = 3
	_, perr = f.a.write("lessons/a.md", "lesson", "third")
	refused(t, "write over a newer version", perr, refuseChanged("lessons/a.md", 2, 3))
}

func TestMemoryVersionReadClearsOnNewConversation(t *testing.T) {
	f := newMemFixture(t)
	f.a.mustWrite("lessons/a.md", "lesson", "first")
	f.a.m.mu.Lock()
	f.a.m.endConv()
	f.a.m.conv, f.a.m.endConv = context.WithCancel(context.Background())
	f.a.m.mu.Unlock()
	f.a.say(2)
	_, perr := f.a.write("lessons/a.md", "lesson", "second")
	refused(t, "write in a new conversation", perr, refuseNotRead("lessons/a.md", 1))
}

func TestMemoryWriteFromTeamOrOutsideIsQuarantined(t *testing.T) {
	for _, l := range []protocol.ContextLevel{protocol.ContextLevelTeam, protocol.ContextLevelOutside} {
		f := newMemFixture(t)
		f.a.setLevel(l)
		res := f.a.mustWrite("lessons/merge-habits.md", "lesson", "prefer rebasing")
		e := f.store.entries[res.ID]
		if res.State != string(memstore.StateQuarantined) || e.Trust != l {
			t.Errorf("write at %s: state %s trust %s", l, res.State, e.Trust)
		}
	}
	for _, l := range []protocol.ContextLevel{protocol.ContextLevelPerson, protocol.ContextLevelServer} {
		f := newMemFixture(t)
		f.a.setLevel(l)
		if res := f.a.mustWrite("lessons/a.md", "lesson", "x"); res.State != string(memstore.StateActive) {
			t.Errorf("write at %s: state %s", l, res.State)
		}
	}
}

func TestMemoryWriteQuarantinedWhenContextLevelUnknown(t *testing.T) {
	f := newMemFixture(t)
	f.a.c.level = noLevels(f.svc)
	res := f.a.mustWrite("procedures/release.md", "procedure", "tag, wait for CI, promote")
	e := f.store.entries[res.ID]
	if e.State != memstore.StateQuarantined || e.Trust != protocol.ContextLevelOutside || e.WorkspaceID != "" {
		t.Errorf("write from an unknown level: state %s trust %s scope %q", e.State, e.Trust, e.WorkspaceID)
	}
	f.a.setLevel("")
	f.a.c.level = f.a.level
	if res = f.a.mustWrite("procedures/other.md", "procedure", "x"); res.State != string(memstore.StateQuarantined) {
		t.Errorf("write from an empty level: %s", res.State)
	}
}

func TestMemoryQuarantineCapFifty(t *testing.T) {
	f := newMemFixture(t)
	f.a.setLevel(protocol.ContextLevelOutside)
	f.store.extra[f.a.m.id] = memstore.Counts{Quarantined: 50}
	_, perr := f.a.write("lessons/a.md", "lesson", "x")
	refused(t, "51st quarantined", perr, refuseQuarCap(protocol.ContextLevelTeam))
	f.a.setLevel(protocol.ContextLevelServer)
	f.a.mustWrite("lessons/a.md", "lesson", "x")
}

func TestMemoryTeamContextCannotReplaceOrRetireAKeptEntry(t *testing.T) {
	f := newMemFixture(t)
	f.a.mustWrite("lessons/a.md", "lesson", "kept")
	f.a.setLevel(protocol.ContextLevelTeam)
	f.a.say(2)
	_, perr := f.a.write("lessons/a.md", "lesson", "changed")
	refused(t, "team write over a kept entry", perr, refuseLowChange("lessons/a.md", protocol.ContextLevelTeam))
	_, perr = f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/a.md", Reason: "wrong"})
	refused(t, "team retire of a kept entry", perr, refuseLowRetire("lessons/a.md", protocol.ContextLevelTeam))
	if res := f.a.mustWrite("lessons/b.md", "lesson", "new"); res.State != string(memstore.StateQuarantined) {
		t.Errorf("new path from team: %s", res.State)
	}
}

func TestMemoryWriteNeverLiftsQuarantine(t *testing.T) {
	f := newMemFixture(t)
	f.a.setLevel(protocol.ContextLevelOutside)
	f.a.mustWrite("lessons/a.md", "lesson", "from outside")
	f.a.setLevel(protocol.ContextLevelServer)
	res := f.a.mustWrite("lessons/a.md", "lesson", "rewritten")
	if res.State != string(memstore.StateQuarantined) || res.Version != 2 {
		t.Errorf("own write over a quarantined entry = %+v", res)
	}
}

func TestMemoryReadResultCarriesEntryTrust(t *testing.T) {
	f := newMemFixture(t)
	f.a.setLevel(protocol.ContextLevelTeam)
	res := f.a.mustWrite("lessons/a.md", "lesson", "x")
	got, perr := f.a.read("lessons/a.md")
	if perr != nil {
		t.Fatal(perr)
	}
	if got.Level != protocol.ContextLevelTeam || got.Entry.Trust != protocol.ContextLevelTeam {
		t.Errorf("read level %s trust %s, want team", got.Level, got.Entry.Trust)
	}
	if !slices.Contains(f.store.touched, res.ID) {
		t.Error("the read counted no use")
	}
	if byID, perr := f.a.read("lessons/" + res.ID); perr != nil || byID.Entry.ID != res.ID {
		t.Errorf("read by folder and id = %+v, %v", byID, perr)
	}
}

func TestMemoryPrivateRefusedInWakeTurn(t *testing.T) {
	f := newMemFixture(t)
	f.a.mustWrite("private/health.md", "private", "x")
	f.a.level.inWake, f.a.level.wake = true, "wake-1"
	_, perr := f.a.write("private/other.md", "private", "x")
	refused(t, "private write in a wake", perr, refusePrivate)
	_, perr = f.a.read("private/health.md")
	refused(t, "private read in a wake", perr, refusePrivate)
}

func TestMemoryPrivateReadMarksContext(t *testing.T) {
	f := newMemFixture(t)
	f.a.mustWrite("lessons/a.md", "lesson", "x")
	if _, perr := f.a.read("lessons/a.md"); perr != nil {
		t.Fatal(perr)
	}
	if len(f.store.marks) != 0 {
		t.Fatal("a read of a lesson marked the context")
	}
	f.a.mustWrite("private/health.md", "private", "x")
	if _, perr := f.a.read("private/health.md"); perr != nil {
		t.Fatal(perr)
	}
	if len(f.store.marks) != 1 {
		t.Fatalf("a private read made %d marks", len(f.store.marks))
	}
	f.store.markErr = errors.New("disk full")
	if res, perr := f.a.read("private/health.md"); perr == nil {
		t.Fatalf("a private read whose mark failed returned %+v", res)
	}
}

func TestPrivateSearchThenSendAndWake(t *testing.T) {
	f := newMemFixture(t)
	f.a.mustWrite("lessons/a.md", "lesson", "deploy steps")
	f.a.mustWrite("private/a.md", "private", "deploy when calm")
	search := func() (protocol.AssistantMyMemorySearchResult, *protocol.Error) {
		var res protocol.AssistantMyMemorySearchResult
		raw, perr := f.a.call(protocol.MethodAssistantMyMemorySearch, protocol.AssistantMyMemorySearchParams{Query: "deploy"})
		if perr == nil {
			_ = json.Unmarshal(raw, &res)
		}
		return res, perr
	}
	res, perr := search()
	if perr != nil || len(res.Results) != 2 || len(f.store.marks) != 1 {
		t.Fatalf("search = %+v, %v; marks %v", res, perr, f.store.marks)
	}
	f.store.markErr = errors.New("disk full")
	if res, perr = search(); perr == nil || len(res.Results) != 0 {
		t.Fatalf("a search whose mark failed returned %+v", res)
	}
	f.store.markErr = nil
	f.a.level.inWake, f.a.level.wake = true, "wake-1"
	if res, perr = search(); perr != nil || len(res.Results) != 1 || res.Results[0].Path != "lessons/a.md" {
		t.Fatalf("wake search = %+v, %v", res, perr)
	}
}

func TestMemorySearchLevelIsLowestReturned(t *testing.T) {
	f := newMemFixture(t)
	f.a.mustWrite("lessons/a.md", "lesson", "release steps")
	f.a.setLevel(protocol.ContextLevelOutside)
	f.a.mustWrite("lessons/b.md", "lesson", "release later")
	var res protocol.AssistantMyMemorySearchResult
	raw, perr := f.a.call(protocol.MethodAssistantMyMemorySearch, protocol.AssistantMyMemorySearchParams{Query: "release"})
	if perr != nil {
		t.Fatal(perr)
	}
	_ = json.Unmarshal(raw, &res)
	if res.Level != protocol.ContextLevelOutside {
		t.Errorf("level = %s, want outside", res.Level)
	}
	raw, _ = f.a.call(protocol.MethodAssistantMyMemorySearch, protocol.AssistantMyMemorySearchParams{Query: "nothing like it"})
	_ = json.Unmarshal(raw, &res)
	if res.Level != protocol.ContextLevelServer || len(res.Results) != 0 {
		t.Errorf("no results: %+v", res)
	}
}

func TestMemoryWriteRecordsAMemoryScreenItem(t *testing.T) {
	f := newMemFixture(t)
	res := f.a.mustWrite("lessons/a.md", "lesson", "x")
	f.a.setLevel(protocol.ContextLevelTeam)
	q := f.a.mustWrite("lessons/b.md", "lesson", "y")
	want := []memoryChip{
		{EntryID: res.ID, Path: "lessons/a.md", Version: 1, State: memstore.StateActive},
		{EntryID: q.ID, Path: "lessons/b.md", Version: 1, State: memstore.StateQuarantined},
	}
	if !slices.Equal(f.a.chips, want) {
		t.Errorf("chips = %+v, want %+v", f.a.chips, want)
	}
}

func TestMemoryRetire(t *testing.T) {
	f := newMemFixture(t)
	res := f.a.mustWrite("procedures/old-deploy.md", "procedure", "x")
	_, perr := f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "procedures/old-deploy.md"})
	refused(t, "retire without a reason", perr, refuseNoReason)
	raw, perr := f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "procedures/old-deploy.md", Reason: "moved to CI"})
	if perr != nil {
		t.Fatal(perr)
	}
	var got protocol.AssistantMyMemoryWriteResult
	_ = json.Unmarshal(raw, &got)
	if got.ID != res.ID || got.Version != 2 || got.State != string(memstore.StateRetired) {
		t.Errorf("retire = %+v", got)
	}
	_, perr = f.a.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "procedures/old-deploy.md", Reason: "again"})
	refused(t, "retire a retired entry", perr, refuseRetired("procedures/old-deploy.md"))
}

func TestConnectorCannotRecall(t *testing.T) {
	f := newMemFixture(t)
	f.a.mustWrite("lessons/a.md", "lesson", "x")
	puts, touched := f.store.puts, len(f.store.touched)
	f.a.m.mu.Lock()
	f.a.m.origin.Door = protocol.AssistantDoorConnector
	f.a.m.mu.Unlock()
	for _, method := range []string{protocol.MethodAssistantMyMemorySearch, protocol.MethodAssistantMyMemoryRead, write, protocol.MethodAssistantMyMemoryRetire} {
		_, perr := f.a.call(method, map[string]string{"path": "lessons/a.md", "kind": "lesson", "body": "y", "query": "x", "reason": "x"})
		refused(t, method+" in a connector turn", perr, refuseConnector(method))
	}
	if f.store.puts != puts || len(f.store.touched) != touched {
		t.Error("a connector turn reached the memory store")
	}
}

// A reply holding a rule's words or a title the index lists reaches a
// connector withheld, and once the conversation's memory tools returned an
// entry a connector gets only the in-Cloudfield line, with the switch on
// and after it is switched off again; for a member with nothing saved the
// reply is today's, byte for byte.
func TestConnectorReplyWithholdsMemory(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	member := f.a.m.id
	if _, err := f.db.AddMemberRule(ctx, store.RuleWrite{Member: member, Words: "keep every summary under five lines", Source: "settings",
		SaidAt: time.Now(), Actor: store.RuleActor{Via: "dashboard"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.PutMemoryEntry(ctx, member, memstore.Write{Kind: memstore.KindProcedure, Slug: "release",
		Body: "# Release steps for the shop\ntag, wait for CI, promote", WrittenBy: memstore.ByPerson,
		SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson}); err != nil {
		t.Fatal(err)
	}
	reply := "Done. I will keep every summary under five lines and follow Release steps for the shop."
	memory := StoreMemory{DB: f.db}
	on := New(Config{Dir: t.TempDir(), Store: f.db, Memory: true, MemoryStore: memory, MemoryIndex: memory, Rules: f.db})
	t.Cleanup(func() { _ = on.Close() })
	off := New(Config{Dir: t.TempDir(), Store: f.db, MemoryIndex: memory, Rules: f.db})
	t.Cleanup(func() { _ = off.Close() })

	if got, err := off.ConnectorReply(ctx, f.b.m.id, reply); err != nil || got != reply {
		t.Fatalf("switch off, nothing saved: %q, %v; want the reply unchanged", got, err)
	}
	want := "Done. I will [memory withheld] and follow [memory withheld]."
	for name, svc := range map[string]*Service{"switch on": on, "switch off after on": off} {
		if got, err := svc.ConnectorReply(ctx, member, reply); err != nil || got != want {
			t.Fatalf("%s: %q, %v; want %q", name, got, err, want)
		}
	}
	if got, err := on.ConnectorReply(ctx, f.b.m.id, reply); err != nil || got != reply {
		t.Fatalf("another member's reply: %q, %v; want it unchanged", got, err)
	}
	if _, perr := f.a.read("procedures/release.md"); perr != nil {
		t.Fatal(perr)
	}
	for name, svc := range map[string]*Service{"switch on": on, "switch off after on": off} {
		if got, err := svc.ConnectorReply(ctx, member, "nothing remembered here"); err != nil ||
			got != "This conversation has read your memory, so the reply is shown only in Cloudfield." {
			t.Fatalf("%s, after a memory read: %q, %v; want only the in-Cloudfield line", name, got, err)
		}
	}
	if got, err := on.ConnectorReply(ctx, f.b.m.id, "nothing remembered here"); err != nil || got != "nothing remembered here" {
		t.Fatalf("another member after member-a's read: %q, %v", got, err)
	}
}

func TestMemoryReadOfAnotherMembersPathReadsAsMissing(t *testing.T) {
	f := newMemFixture(t)
	res := f.a.mustWrite("lessons/a.md", "lesson", "member-a's lesson")
	_, missing := f.b.read("lessons/nothing.md")
	_, other := f.b.read("lessons/a.md")
	_, byID := f.b.read("lessons/" + res.ID)
	refused(t, "member-b reads member-a's path", other, refuseMissing("lessons/a.md"))
	refused(t, "member-b reads member-a's id", byID, refuseMissing("lessons/"+res.ID))
	if missing.Code != other.Code {
		t.Errorf("missing [%d], another member's [%d]", missing.Code, other.Code)
	}
}

func TestMemoryWriteSamePathTwoMembersIndependent(t *testing.T) {
	f := newMemFixture(t)
	a := f.a.mustWrite("lessons/a.md", "lesson", "a")
	b := f.b.mustWrite("lessons/a.md", "lesson", "b")
	if a.ID == b.ID || !a.Created || !b.Created || f.store.entries[a.ID].Body != "a" {
		t.Errorf("two members' writes at one path: %+v %+v", a, b)
	}
}

func TestMemoryWriteHoldsNoCall(t *testing.T) {
	f := newMemFixture(t)
	f.a.setLevel(protocol.ContextLevelOutside)
	f.a.mustWrite("lessons/a.md", "lesson", "x")
	_, _ = f.a.write("rules/a.md", "rule", "x")
	f.a.setLevel(protocol.ContextLevelServer)
	f.a.mustWrite("lessons/b.md", "lesson", "x")
	if _, perr := f.a.call(protocol.MethodRunList, struct{}{}); perr != nil {
		t.Fatal(perr)
	}
	if !slices.Equal(f.next.methods, []string{protocol.MethodRunList}) {
		t.Errorf("passed on %v", f.next.methods)
	}
}
