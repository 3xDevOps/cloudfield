package memory

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type downBus struct{ events.Bus }

func (downBus) Publish(context.Context, events.Event) (events.Event, error) {
	return events.Event{}, errors.New("bus down")
}

type downSearch struct{ Store }

func (downSearch) SearchMemory(context.Context, store.MemoryQuery) ([]*store.Memory, error) {
	return nil, errors.New("search down")
}

// Once the note is stored, a failure after the write is a warning on the
// stored note, so a retry is not told the note is a duplicate it never saw.
func TestAddReturnsTheStoredNoteWhenLaterStepsFail(t *testing.T) {
	for _, tc := range []struct {
		name    string
		broken  func(f *fixture) Config
		agent   bool
		replace bool
		want    func(id, old string) []string
	}{
		{name: "event", broken: func(f *fixture) Config {
			return Config{Store: storetest.Unscoped{DB: f.db}, Bus: downBus{f.bus}, Log: f.log}
		}, want: func(id, _ string) []string {
			return []string{"Activity may not show that " + id + " was added: bus down"}
		}},
		{name: "agent event", agent: true, broken: func(f *fixture) Config {
			return Config{Store: storetest.Unscoped{DB: f.db}, Bus: downBus{f.bus}, Log: f.log}
		}, want: func(id, _ string) []string {
			return []string{"Activity may not show that " + id + " was added: bus down"}
		}},
		{name: "replacement event", replace: true, broken: func(f *fixture) Config {
			return Config{Store: storetest.Unscoped{DB: f.db}, Bus: downBus{f.bus}, Log: f.log}
		}, want: func(id, old string) []string {
			return []string{"Activity may not show that " + id + " was added: bus down",
				"Activity may not show that " + old + " was replaced: bus down"}
		}},
		{name: "similar", broken: func(f *fixture) Config {
			return Config{Store: downSearch{storetest.Unscoped{DB: f.db}}, Bus: f.bus, Log: f.log}
		}, want: func(string, string) []string {
			return []string{"similar notes could not be listed: search down"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			healthy := f.svc
			p := protocol.MemoryAddParams{WorkspaceID: string(f.ws.ID), Kind: protocol.MemoryKindGotcha, Text: "The CI runner needs Docker."}
			var old string
			if tc.replace {
				old = f.memberAdd(f.dana, protocol.MemoryAddParams{Kind: protocol.MemoryKindGotcha, Text: "The CI runner needs Podman."}).Item.ID
				p.Supersedes = old
			}
			svc, err := New(tc.broken(f))
			if err != nil {
				t.Fatal(err)
			}
			f.svc = svc
			var res protocol.MemoryAddResult
			if tc.agent {
				res, err = f.agentAdd(f.run(f.dana, "codex", "fix ci"), p)
			} else {
				res, err = svc.Add(context.Background(), f.dana.ID, p)
			}
			if err != nil {
				t.Fatalf("Add = %v, want the stored note", err)
			}
			if res.Item.ID == "" || res.Duplicate || !slices.Equal(res.Warnings, tc.want(res.Item.ID, old)) {
				t.Fatalf("Add = %+v, want a new note with warnings %q", res, tc.want(res.Item.ID, old))
			}
			found, err := healthy.Search(context.Background(), f.dana.ID, protocol.MemorySearchParams{WorkspaceID: string(f.ws.ID)})
			if err != nil {
				t.Fatal(err)
			}
			if len(found.Items) != 1 || found.Items[0].ID != res.Item.ID {
				t.Fatalf("live notes = %+v, want only %s", found.Items, res.Item.ID)
			}
		})
	}
}

// A pin that is stored but whose event is not published is a warning: the
// note is in every brief, so an error saying it is not pinned would be false.
func TestAddPinWithFailingPublishReturnsThePinnedNote(t *testing.T) {
	f := newFixture(t)
	healthy := f.svc
	svc, err := New(Config{Store: storetest.Unscoped{DB: f.db}, Bus: downBus{f.bus}, Log: f.log})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Add(context.Background(), f.dana.ID, protocol.MemoryAddParams{WorkspaceID: string(f.ws.ID),
		Kind: protocol.MemoryKindConvention, Text: "Use bun in web/; never npm.", Pin: true})
	if err != nil {
		t.Fatalf("Add = %v, want the pinned note", err)
	}
	id := res.Item.ID
	want := []string{"Activity may not show that " + id + " was added: bus down",
		"Activity may not show that " + id + " was pinned: bus down"}
	if id == "" || res.Item.PinnedAt == nil || !slices.Equal(res.Warnings, want) {
		t.Fatalf("Add = %+v, want a pinned note with warnings %q", res, want)
	}
	found, err := healthy.Search(context.Background(), f.dana.ID, protocol.MemorySearchParams{WorkspaceID: string(f.ws.ID), Pinned: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Items) != 1 || found.Items[0].ID != id {
		t.Fatalf("pinned notes = %+v, want only %s", found.Items, id)
	}
}
