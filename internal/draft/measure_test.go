package draft

import (
	"strings"
	"testing"
)

func sealedFixture(owner Owner, size int64) Snapshot {
	return Snapshot{Total: limit, Seal: Seal{Owner: owner, Version: 1, RootMount: 1, Draft: "draft", Generation: 1, Digest: strings.Repeat("a", 64), Complete: true, Verified: true, Files: []SealedFile{
		{Path: "etc/config", Mount: 1, Device: 1, Inode: 1, Links: 1, Size: 1, Ranges: []FileRange{{0, 1, "data"}}},
		{Path: "usr/bin/tool", Mount: 1, Device: 1, Inode: 2, Links: 1, Mode: 0755, Size: size, Ranges: []FileRange{{0, size, "data"}}},
	}}}
}

func TestValidateImport(t *testing.T) {
	owner := Owner{"cluster", "team", "member"}
	s := sealedFixture(owner, limit-1)
	pin := Result{Version: 1, Owner: owner, Status: "pinned", Draft: s.Draft, Generation: 1, Digest: s.Digest, Total: limit}
	f := &s.Files[1]
	f.Size = limit + 9
	f.Ranges = []FileRange{{0, 1, "data"}, {1, 11, "hole"}, {11, limit + 9, "data"}}
	f.Links = 2
	link := *f
	link.Path = "bin/tool"
	s.Files = append(s.Files, link)
	s, err := NewSnapshot(s.Seal)
	if err != nil || s.Total != limit {
		t.Fatal(s.Total, err)
	}
	if err := ValidateImport(pin, s); err != nil {
		t.Fatal(err)
	}
	over := sealedFixture(owner, limit)
	if err := ValidateImport(pin, over); err != errOversize {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Snapshot){
		"version":    func(s *Snapshot) { s.Version++ },
		"total":      func(s *Snapshot) { s.Total-- },
		"overlap":    func(s *Snapshot) { s.Files[0].Ranges = []FileRange{{0, 1, "data"}, {0, 1, "hole"}} },
		"generation": func(s *Snapshot) { s.Generation++ },
		"traversal":  func(s *Snapshot) { s.Complete = false },
		"mount":      func(s *Snapshot) { s.Files[2].Mount++ },
		"device":     func(s *Snapshot) { s.Files[2].Device++ },
		"duplicate":  func(s *Snapshot) { s.Files[2].Path = s.Files[1].Path },
		"links":      func(s *Snapshot) { s.Files = s.Files[:2] },
		"ranges":     func(s *Snapshot) { s.Files[2].Ranges = nil },
		"gap":        func(s *Snapshot) { s.Files[0].Ranges = nil },
		"unknown":    func(s *Snapshot) { s.Files[0].Ranges = []FileRange{{0, 1, ""}} },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := s
			candidate.Files = append([]SealedFile(nil), s.Files...)
			change(&candidate)
			if ValidateImport(pin, candidate) == nil {
				t.Fatal("accepted incomplete snapshot")
			}
		})
	}
}
