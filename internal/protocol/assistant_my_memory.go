package protocol

import (
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// ContextLevel is how far a context's text can be trusted: person,
// server, own, team or outside. A memory entry's trust is the level of the
// context that wrote it.
type ContextLevel = memstore.Level

const (
	ContextLevelPerson  = memstore.LevelPerson
	ContextLevelServer  = memstore.LevelServer
	ContextLevelOwn     = memstore.LevelOwn
	ContextLevelTeam    = memstore.LevelTeam
	ContextLevelOutside = memstore.LevelOutside
)

// FeatureAssistantMemory marks a server started with -assistant-memory:
// the Assistant keeps memory and rules, and the dashboard shows Settings →
// Memory's documents and Settings → Rules.
const FeatureAssistantMemory = "assistant-memory"

// FeatureAssistantRules marks a server where -assistant-memory is off but
// rules saved while it was on still apply; the dashboard lists Settings →
// Rules read-mostly.
const FeatureAssistantRules = "assistant-rules"

// FeatureAssistantScreens marks a server started with -assistant-screens
// and -assistant-memory: cloudfield_present offers kinds beyond rule.
const FeatureAssistantScreens = "assistant-screens"

// The Assistant's memory methods, served only on its tool socket for the
// socket's member; never on the control channel, never to a connector.
const (
	MethodAssistantMyMemorySearch = "assistant.my_memory.search"
	MethodAssistantMyMemoryRead   = "assistant.my_memory.read"
	MethodAssistantMyMemoryWrite  = "assistant.my_memory.write"
	MethodAssistantMyMemoryRetire = "assistant.my_memory.retire"
)

type AssistantMyMemorySearchParams struct {
	Query string `json:"query"`
	Kind  string `json:"kind,omitempty"`
	Scope string `json:"scope,omitempty"`
}

// AssistantMyMemoryPathParams names an entry by "<folder>/<slug>.md" or
// "<folder>/<id>".
type AssistantMyMemoryPathParams struct {
	Path string `json:"path"`
}

type AssistantMyMemoryWriteParams struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Body   string `json:"body"`
	Reason string `json:"reason,omitempty"`
}

type AssistantMyMemoryRetireParams struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// AssistantMyMemoryReadResult carries the entry and, as Level, the trust
// of the text it returned.
type AssistantMyMemoryReadResult struct {
	Entry AssistantMemoryEntry `json:"entry"`
	Level ContextLevel         `json:"level"`
}

// AssistantMyMemoryExcerpt is one search hit, its text cut to at most
// 2 KiB.
type AssistantMyMemoryExcerpt struct {
	// Source is entry, conversation or question.
	Source  string       `json:"source"`
	Path    string       `json:"path"`
	Kind    string       `json:"kind"`
	Version int          `json:"version,omitempty"`
	State   string       `json:"state"`
	Trust   ContextLevel `json:"trust"`
	Date    time.Time    `json:"date"`
	Text    string       `json:"text"`
}

// AssistantMyMemorySearchResult holds at most 5 excerpts; More counts the
// hits past them and Level is the lowest trust among them.
type AssistantMyMemorySearchResult struct {
	Results []AssistantMyMemoryExcerpt `json:"results"`
	More    int                        `json:"more"`
	Query   string                     `json:"query"`
	Level   ContextLevel               `json:"level"`
}

// AssistantMyMemoryWriteResult is a stored write or retire.
type AssistantMyMemoryWriteResult struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Version  int    `json:"version"`
	State    string `json:"state"`
	Created  bool   `json:"created"`
	Previous int    `json:"previous,omitempty"`
}
