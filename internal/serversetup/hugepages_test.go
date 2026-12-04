package serversetup

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAllowGuestHugePagesRaisesOnlyNeverAndLeavesDenyAlone(t *testing.T) {
	const never, advise = "always within_size advise [never] deny force\n", "always within_size [advise] never deny force\n"
	const always, deny = "[always] within_size advise never deny force\n", "always within_size advise never [deny] force\n"
	for _, tc := range []struct {
		policy, after, holes string
		changed              []string
	}{
		{never, "advise", "0", []string{"khugepaged/max_ptes_none: 511 to 0", "shmem_enabled: never to advise"}},
		{advise, advise, "0", []string{"khugepaged/max_ptes_none: 511 to 0"}},
		{always, always, "0", []string{"khugepaged/max_ptes_none: 511 to 0"}},
		{deny, deny, "511\n", nil},
	} {
		dir := t.TempDir()
		policy, holes := filepath.Join(dir, "shmem_enabled"), filepath.Join(dir, "khugepaged/max_ptes_none")
		if err := errors.Join(os.Mkdir(filepath.Dir(holes), 0o755), os.WriteFile(holes, []byte("511\n"), 0o644), os.WriteFile(policy, []byte(tc.policy), 0o644)); err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, c := range tc.changed {
			want = append(want, filepath.Join(dir, c))
		}
		changed, err := AllowGuestHugePages(dir)
		if err != nil || !slices.Equal(changed, want) {
			t.Errorf("%q: changed %q, %v; want %q", tc.policy, changed, err, want)
		}
		if after, _ := os.ReadFile(policy); string(after) != tc.after {
			t.Errorf("%q: shmem_enabled holds %q, want %q", tc.policy, after, tc.after)
		}
		if after, _ := os.ReadFile(holes); string(after) != tc.holes {
			t.Errorf("%q: max_ptes_none holds %q, want %q", tc.policy, after, tc.holes)
		}
		if tc.after == "advise" {
			continue
		}
		if changed, err = AllowGuestHugePages(dir); err != nil || len(changed) != 0 {
			t.Errorf("%q: a second call changed %q, %v; want nothing left to change", tc.policy, changed, err)
		}
	}
	if _, err := AllowGuestHugePages(t.TempDir()); err == nil {
		t.Error("a host without the policy file: no error")
	}
}
