package sshd

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestServerAwakeReadsACarriedSessionsTitleAsItsCallerDoes: a person reads
// the title a carried session gave itself and the task its parent gave it;
// another member's Assistant reads a name of the server's in place of the
// title and the line in place of the task of a session with no title.
func TestServerAwakeReadsACarriedSessionsTitleAsItsCallerDoes(t *testing.T) {
	c := newLiftEnv(t)
	c.srv.cfg.AwakeSettings = true
	ctx := t.Context()
	if err := c.db.SetRunTitle(ctx, c.run.ID, "quokkatitle"); err != nil {
		t.Fatal(err)
	}
	child := newCarryChild(t, c.testEnv, c.run, c.member.ID, "quokkatask")
	if _, err := c.db.AdoptCarriedTrees(ctx, c.member.ID, []domain.RunID{c.run.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	c.runs.awake = []domain.AwakeSession{{Run: c.run.ID, Member: c.member.ID}, {Run: child.ID, Member: c.member.ID}}
	di := carryOutsiders(t, c, c.run.ID)["a member who controls the session"]

	titles := func(who string, client *Local) map[string]string {
		t.Helper()
		raw, perr := client.Call(ctx, protocol.MethodServerAwake, json.RawMessage(`{}`))
		var got protocol.ServerAwake
		if perr != nil || json.Unmarshal(raw, &got) != nil || len(got.Holding) != 2 {
			t.Fatalf("%s: server.awake = %s, %v; want both sessions named", who, raw, perr)
		}
		return map[string]string{got.Holding[0].RunID: got.Holding[0].Title, got.Holding[1].RunID: got.Holding[1].Title}
	}
	for who, client := range map[string]*Local{"the owner": c.srv.Local(c.member.ID), "a member who controls the session": c.srv.Local(di)} {
		if got := titles(who, client); got[string(c.run.ID)] != "quokkatitle" || got[string(child.ID)] != "quokkatask" {
			t.Errorf("%s reads %v; want the title and the task as written", who, got)
		}
	}
	got := titles("that member's Assistant", c.srv.AssistantLocal(di))
	name, line := fmt.Sprintf(carry.HiddenTitle, "Ada"), fmt.Sprintf(carry.HiddenLine, "Ada")
	if got[string(c.run.ID)] != name || got[string(child.ID)] != line {
		t.Errorf("that member's Assistant reads %v; want %q for the title and %q for the task", got, name, line)
	}
}
