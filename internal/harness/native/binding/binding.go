// Package binding describes the native session selection shared by the
// controller store and the harness adapters.
package binding

import (
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type Scope struct {
	CodexHome                               string `json:",omitempty"`
	CodexVM                                 bool   `json:",omitempty"`
	Run                                     domain.RunID
	Team, Worker                            string
	ControllerRevision, Attempt, Generation int64
	Wake                                    uint64
	Image                                   artifact.Digest
	Adapter                                 string
	Schema                                  int
	Mode, NativeID, CWD                     string
	ACPHistory                              artifact.Digest
	Profile                                 artifact.Digest `json:",omitzero"`
}

// Ref is the controller's durable selection. Pin binds the previous
// selection to the manifest, which also names the independent ACP log.
type Ref struct {
	Scope         Scope
	Previous, Pin artifact.Digest
}
