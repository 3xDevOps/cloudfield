package server

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest/home"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

func TestWorkerProfileShares(t *testing.T) {
	const guest = "/home/test"
	const state = guest + "/.codex/vm-sqlite"
	h := &hostpb.HostSpec{WorkingDir: "/workspace", StateDisk: true, Env: []string{"HOME=" + guest, "CODEX_SQLITE_HOME=" + state}, Home: []*hostpb.HomeShare{{Target: guest}}}
	files := &home.Config{Shares: []home.Share{{Source: "/scratch"}}}
	if got := workerProfile("pi", h, files, state); got == nil || got.Source != "/scratch" {
		t.Fatal("private home")
	}
	for _, rel := range []string{".codex/sessions", ".codex/archived_sessions"} {
		h.Home = append(h.Home, &hostpb.HomeShare{Target: guest + "/" + rel})
		files.Shares = append(files.Shares, home.Share{Source: "/member", Subpath: rel})
	}
	if got := workerProfile("codex", h, files, state); got == nil || got.Source != "/member" || got.Guest != guest {
		t.Fatal("conversation shares")
	}
	files.Shares[2].Source = "/other"
	if workerProfile("codex", h, files, state) != nil {
		t.Fatal("inconsistent source")
	}
}
