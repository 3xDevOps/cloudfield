package protocol

import "github.com/3xDevOps/cloudfield/internal/memstore"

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
