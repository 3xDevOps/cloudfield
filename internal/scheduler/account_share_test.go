package scheduler

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const (
	launcherImage = "cloudfield/ada:1"
	ownerImage    = "cloudfield/grace:1"
)

// Ada and Grace each have a separate home and saved image.
type accountEnv struct {
	*testEnv
	owner     *domain.Member
	ownerHome string
	adaHome   string
}

func newAccountEnv(t *testing.T, mutate func(*Config)) *accountEnv {
	t.Helper()
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Harnesses["claude"] = HarnessSpec{TUIArgs: []string{"fake-claude", "{task}"}}
		cfg.Harnesses["omp"] = HarnessSpec{TUIArgs: []string{"fake-omp", "{task}"}}
		if mutate != nil {
			mutate(cfg)
		}
	})
	owner := &domain.Member{DisplayName: "Grace", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.images = map[string]string{launcherImage: "ada", ownerImage: "grace"}
	e.rt.mu.Unlock()
	for member, image := range map[domain.MemberID]string{e.member.ID: launcherImage, owner.ID: ownerImage} {
		if err := e.db.UpdateMemberImage(t.Context(), member, image); err != nil {
			t.Fatal(err)
		}
	}
	ownerHome, err := e.cfg.Homes.Path(owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	adaHome, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &accountEnv{testEnv: e, owner: owner, ownerHome: ownerHome, adaHome: adaHome}
}

func writeHomeFiles(t *testing.T, home string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		name := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		body := "secret of " + rel
		if rel == claudeLogin {
			body = defaultLoginFile
		}
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestForeignAccountLaunchIsDeniedBeforeProvisioning(t *testing.T) {
	e := newAccountEnv(t, nil)
	for _, login := range []domain.LoginID{"", "lgn-work000000"} {
		_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.owner.ID, "foreign", "claude", domain.LaunchTUI, domain.LaunchOptions{AccountLogin: login})
		if !errors.Is(err, errForeignAccount) || e.containerCount() != 0 {
			t.Fatalf("launch on another member's login %q: %v, %d containers", login, err, e.containerCount())
		}
	}
}

func (e *accountEnv) containerCount() int {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	return len(e.rt.containers)
}

func within(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && filepath.IsLocal(rel)
}

func replaceWithLink(t *testing.T, name, target string) {
	t.Helper()
	if err := os.RemoveAll(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func ownerOf(t *testing.T, name string) uint32 {
	t.Helper()
	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Uid
}

const recipientImage = "cloudfield/lin:1"

// addRecipient adds a second member, Lin, with a saved image of their own.
func (e *accountEnv) addRecipient(t *testing.T) *domain.Member {
	t.Helper()
	lin := &domain.Member{DisplayName: "Lin", PublicKey: testPublicKey(t), Color: "#4363d8", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), lin); err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.images[recipientImage] = "lin"
	e.rt.mu.Unlock()
	if err := e.db.UpdateMemberImage(t.Context(), lin.ID, recipientImage); err != nil {
		t.Fatal(err)
	}
	return lin
}

// clearHomeMember makes run a row from before account shares were narrowed
// (store migration v46), when a run's container mounted its account's whole
// home.
func (e *testEnv) clearHomeMember(t *testing.T, run domain.RunID) {
	t.Helper()
	raw, err := sql.Open("sqlite", filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err = raw.ExecContext(t.Context(), `UPDATE runs SET home_member_id = NULL WHERE id = ?`, run); err != nil {
		t.Fatal(err)
	}
}
