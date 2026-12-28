package artifact

import (
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestDeleteProofCoversEveryCheckoutAndDisk(t *testing.T) {
	disk := Digest{9}
	keys := []domain.RunID{"session", "extra"}
	makeReceipt := func(kind string, key domain.RunID, id byte) Receipt {
		return Receipt{Run: "session", Generation: 3, Wake: 7, Kind: kind, Checkout: key,
			Manifest: Digest{id}, Size: 100, At: time.Now()}
	}
	state := makeReceipt("state", "", 1)
	state.Disk = disk
	good := []Receipt{state, makeReceipt("tree", keys[0], 2), makeReceipt("carry", keys[0], 3), makeReceipt("park", keys[1], 4)}
	verify := func(set []Receipt) error {
		return VerifyDelete("session", 3, 7, disk, keys, set)
	}
	if err := verify(good); err != nil {
		t.Fatal(err)
	}
	for i := range good {
		if err := verify(slices.Delete(slices.Clone(good), i, i+1)); err == nil {
			t.Fatalf("accepted missing %s", good[i].Kind)
		}
	}
	for name, mutate := range map[string]func([]Receipt){
		"prior wake":       func(r []Receipt) { r[0].Wake-- },
		"prior generation": func(r []Receipt) { r[1].Generation-- },
		"another session":  func(r []Receipt) { r[2].Run = "other" },
		"another checkout": func(r []Receipt) { r[3].Checkout = keys[0] },
		"changed disk":     func(r []Receipt) { r[0].Disk[0]++ },
		"unverified":       func(r []Receipt) { r[3].Manifest = Digest{} },
		"repeated":         func(r []Receipt) { r[2].Manifest = r[1].Manifest },
		"unknown kind":     func(r []Receipt) { r[2].Kind = "other" },
	} {
		r := slices.Clone(good)
		mutate(r)
		if err := verify(r); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := VerifyDelete("session", 3, 7, Digest{}, keys, good[1:]); err != nil {
		t.Fatal(err)
	}
	if err := verify(append(good, makeReceipt("park", keys[0], 5))); err == nil {
		t.Fatal("accepted competing proof for the same checkout")
	}
}
