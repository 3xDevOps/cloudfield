package serversetup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// HugePagesDir holds the host's transparent huge page settings.
const HugePagesDir = "/sys/kernel/mm/transparent_hugepage"

// AllowGuestHugePages lets the host back a booting guest's memory with
// 2 MiB pages, by two settings in dir, and returns each one it changed with
// the value it replaced. A guest's memory is a memfd, whose huge page policy
// is shmem_enabled alone: it moves never to advise, under which only shared
// memory that asks gets huge pages, as Cloud Hypervisor asks for a guest's.
// deny is an administrator's refusal and stays, and nothing else is written
// then; the other policies already serve the request. khugepaged/max_ptes_none
// goes to 0: at the kernel's 511 khugepaged merges any 2 MiB range holding one
// page into a huge page, which takes back from the host every page of the
// range a guest had returned.
func AllowGuestHugePages(dir string) ([]string, error) {
	const what = "back session VM memory with 2 MiB pages"
	policy := filepath.Join(dir, "shmem_enabled")
	data, err := os.ReadFile(policy)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	_, rest, _ := strings.Cut(string(data), "[")
	was, _, ok := strings.Cut(rest, "]")
	if !ok {
		return nil, fmt.Errorf("%s: %s names no policy in force: %q", what, policy, data)
	}
	if was == "deny" {
		return nil, nil
	}
	var changed []string
	holes := filepath.Join(dir, "khugepaged/max_ptes_none")
	if data, err = os.ReadFile(holes); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if found := strings.TrimSpace(string(data)); found != "0" {
		if err = os.WriteFile(holes, []byte("0"), 0o644); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		changed = append(changed, fmt.Sprintf("%s: %s to 0", holes, found))
	}
	if was == "never" {
		if err = os.WriteFile(policy, []byte("advise"), 0o644); err != nil {
			return changed, fmt.Errorf("%s: %w", what, err)
		}
		changed = append(changed, policy+": never to advise")
	}
	return changed, nil
}
