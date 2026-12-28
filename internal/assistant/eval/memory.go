package eval

import (
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memfile"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// FullMemory is a MEMORY.md rendered by the server's own renderer from
// made-up rules and entries, more than fit, so it is filled to its cap.
func FullMemory(now time.Time) string {
	in := memfile.Input{Mode: memfile.ModeOn, BuiltAt: now, Workspaces: []domain.WorkspaceID{"ws-shop", "ws-api"}}
	for i := range 80 {
		in.Rules = append(in.Rules, memfile.Rule{ID: fmt.Sprintf("rul-eval-%02d", i), Words: fmt.Sprintf("ask me before changing area %d of shop", i),
			Workspace: "ws-shop", SaidAt: now.Add(-time.Duration(i) * time.Hour), Path: fmt.Sprintf("rules/area-%d.md", i)})
	}
	for i := range 400 {
		in.Entries = append(in.Entries, memstore.Entry{ID: fmt.Sprintf("mem-eval-%03d", i), Slug: fmt.Sprintf("lesson-%d", i),
			Kind: memstore.KindLesson, State: memstore.StateActive, WrittenBy: memstore.ByPerson,
			Body: fmt.Sprintf("# Lesson %d about the orders export\n\nKeep the export small.", i), UpdatedAt: now.Add(-time.Duration(i) * time.Minute)})
	}
	return memfile.Render(in).Text
}
