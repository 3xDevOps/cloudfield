//go:build linux

package fleetsession_test

import (
	"encoding/json"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
)

// An ask for a made create is its own ask: it is answered by Made alone,
// and where Made refuses, the stream is refused and the admission is not
// answered in its place. An ask this machine does not know is refused.
func TestAnAskForAMadeCreateIsNeverAnsweredWithItsAdmission(t *testing.T) {
	e := newTeamEnd(t, nil)
	answer := func(asked int, run string) (workercheck.Admission, error) {
		raw, err := json.Marshal(linkwire.AdmissionAsk{Admission: asked, Run: run, Generation: 1})
		if err != nil {
			t.Fatal(err)
		}
		ch, _, err := e.controller.OpenChannel(hostproto.ChannelGuest, raw)
		if err != nil {
			return workercheck.Admission{}, err
		}
		defer func() { _ = ch.Close() }()
		var admission workercheck.Admission
		return admission, linkwire.ReadFrame(ch, &admission)
	}
	if got, err := answer(linkwire.AskAdmitted, "run-cut"); err != nil || got.CreateID != "admitted" {
		t.Fatalf("the admission = %+v, %v", got, err)
	}
	if got, err := answer(linkwire.AskMade, "run-made"); err != nil || got.CreateID != "made" {
		t.Fatalf("a made create = %+v, %v", got, err)
	}
	if got, err := answer(linkwire.AskMade, "run-cut"); err == nil {
		t.Fatalf("a create that was cut short was answered %+v", got)
	}
	if got, err := answer(3, "run-made"); err == nil {
		t.Fatalf("an ask this machine does not know was answered %+v", got)
	}
}
