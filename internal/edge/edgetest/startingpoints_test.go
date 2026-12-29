package edgetest

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
)

// Build 290 was already published before the fresh-install cutover. Later
// builds may also precede it, so check the signed commit's tree as well.
const firstPossibleCloudfieldBuild = 291

// This tree's test builds are stable v99.0.<n> at qualifyBuild+n, above
// any release. Build 0 of that series stands in for the first install.
const (
	qualifyVersion = "v99.0."
	qualifyBuild   = 9000000
)

// An empty commit means build the starting image from this tree.
type start struct {
	tag, commit string
	build       int
}

// chooseStarts keeps each release a pointer names once, unless it is
// above ours by (build, hotfix): hosts on that channel never take ours,
// as with a hotfix for an older line. A zero build is not a channel
// release, so it qualifies from every eligible pointer. With no eligible
// predecessor the first release still runs the whole upgrade exercise.
func chooseStarts(pointers []selfupdate.Pointer, ours selfupdate.Mark, renamed func(selfupdate.Pointer) bool) []start {
	var starts []start
	for _, p := range pointers {
		above := p.Build > ours.Build || p.Build == ours.Build && p.Hotfix > ours.Hotfix
		if p.Build < firstPossibleCloudfieldBuild || ours.Build > 0 && above || slices.ContainsFunc(starts, func(s start) bool { return s.tag == p.Tag }) {
			continue
		}
		if renamed(p) {
			starts = append(starts, start{tag: p.Tag, commit: p.Commit, build: p.Build})
		}
	}
	if len(starts) == 0 {
		return []start{{tag: qualifyVersion + "0", build: qualifyBuild}}
	}
	return starts
}

func TestChooseStarts(t *testing.T) {
	ptr := func(tag string, build, hotfix int) selfupdate.Pointer {
		return selfupdate.Pointer{Tag: tag, Commit: "commit-" + tag, Build: build, Hotfix: hotfix}
	}
	stable, beta, nightly := ptr("v0.10.0", 500, 0), ptr("v0.11.0-beta.2", 540, 0), ptr("v0.11.0-nightly.9", 560, 0)
	from := func(p selfupdate.Pointer) start { return start{tag: p.Tag, commit: p.Commit, build: p.Build} }
	self := []start{{tag: "v99.0.0", build: 9000000}}
	for _, tc := range []struct {
		name     string
		pointers []selfupdate.Pointer
		ours     selfupdate.Mark
		want     []start
	}{
		{"no pointers", nil, selfupdate.Mark{}, self},
		{"before the cutover", []selfupdate.Pointer{ptr("v0.14.0-nightly.1", 290, 0)}, selfupdate.Mark{}, self},
		{"further pre-cutover nightly", []selfupdate.Pointer{ptr("v0.14.0-nightly.2", 291, 0)}, selfupdate.Mark{Build: 292}, self},
		{"first possible renamed build", []selfupdate.Pointer{ptr("v0.14.0", 291, 0)}, selfupdate.Mark{Build: 292}, []start{from(ptr("v0.14.0", 291, 0))}},
		{"mixed channels", []selfupdate.Pointer{ptr("v0.14.0-nightly.2", 291, 0), beta}, selfupdate.Mark{}, []start{from(beta)}},
		{"a nightly upgrades from all three", []selfupdate.Pointer{stable, beta, nightly}, selfupdate.Mark{Build: 561}, []start{from(stable), from(beta), from(nightly)}},
		{"a hotfix for an older line skips the newer stable and beta", []selfupdate.Pointer{stable, beta}, selfupdate.Mark{Build: 400, Hotfix: 1}, self},
		{"a hotfix of the current stable upgrades from it", []selfupdate.Pointer{stable, beta}, selfupdate.Mark{Build: 500, Hotfix: 1}, []start{from(stable)}},
		{"a promotion upgrades from the same build", []selfupdate.Pointer{stable, ptr("v0.11.0-beta.2", 540, 0)}, selfupdate.Mark{Build: 540}, []start{from(stable), from(beta)}},
		{"a build below a hotfix of the same build skips it", []selfupdate.Pointer{ptr("v0.10.1", 500, 1)}, selfupdate.Mark{Build: 500}, self},
		{"stable and beta naming one release start once", []selfupdate.Pointer{stable, ptr("v0.10.0", 500, 0)}, selfupdate.Mark{Build: 541}, []start{from(stable)}},
		{"no build given qualifies from every pointer", []selfupdate.Pointer{stable, nightly}, selfupdate.Mark{}, []start{from(stable), from(nightly)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renamed := func(p selfupdate.Pointer) bool {
				if p.Build < 291 {
					t.Fatalf("inspected a pre-cutover release: %s", p.Tag)
				}
				return p.Tag != "v0.14.0-nightly.2"
			}
			if got := chooseStarts(tc.pointers, tc.ours, renamed); !slices.Equal(got, tc.want) {
				t.Fatalf("chooseStarts = %v, want %v", got, tc.want)
			}
		})
	}
}
