package gitengine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// paddingGuest is packingGuest that, as the guest does, leaves out a have
// its checkout lacks, and whose pack also holds the objects pad names,
// which no want reaches.
type paddingGuest struct {
	packingGuest
	pad *[]string
}

func (g paddingGuest) Objects(req *guestpb.ObjectsRequest, stream grpc.ServerStreamingServer[guestpb.Chunk]) error {
	var revs strings.Builder
	for _, id := range req.GetWants() {
		revs.WriteString(id + "\n")
	}
	for _, id := range req.GetHaves() {
		if exec.Command("git", "-C", g.checkout, "cat-file", "-e", id).Run() == nil {
			revs.WriteString("^" + id + "\n")
		}
	}
	list := exec.Command("git", "-C", g.checkout, "rev-list", "--objects", "--no-object-names", "--stdin")
	list.Stdin = strings.NewReader(revs.String())
	listed, err := list.Output()
	if err != nil {
		return err
	}
	cmd := exec.Command("git", "-C", g.checkout, "pack-objects", "--stdout", "--quiet")
	objects := string(listed)
	for _, id := range *g.pad {
		objects += id + "\n"
	}
	cmd.Stdin = strings.NewReader(objects)
	pack, err := cmd.Output()
	if err != nil {
		return err
	}
	return stream.Send(&guestpb.Chunk{Data: pack})
}

// paddedReceive is started with a VM whose guest is older than Counted and,
// with padBytes above 0, pads its pack with a blob of padBytes that no tree
// names, returned too.
func paddedReceive(t *testing.T, padBytes int) (*baseReceive, string) {
	t.Helper()
	var pad []string
	r := newBaseReceiveServing(t, func(checkout string) guestpb.GitServer {
		return paddingGuest{packingGuest: packingGuest{checkout: checkout}, pad: &pad}
	})
	if err := r.e.writeRunMeta(baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	r.e.markRecordedPinned(r.repo)
	if padBytes == 0 {
		return r, ""
	}
	path := filepath.Join(t.TempDir(), "pad.bin")
	bigFile(t, path, 7, padBytes)
	pad = append(pad, gitOutput(t, r.checkout, "hash-object", "-w", path))
	return r, pad[0]
}

// chargeEachObject makes each object a VM sends count bytes, until t ends.
func chargeEachObject(t *testing.T, bytes uint64) {
	t.Helper()
	was := sentObjectBytes
	sentObjectBytes = bytes
	t.Cleanup(func() { sentObjectBytes = was })
}

func (r *baseReceive) size(t *testing.T, ids ...string) uint64 {
	t.Helper()
	var total uint64
	for _, id := range ids {
		size, err := strconv.ParseUint(gitOutput(t, r.checkout, "cat-file", "-s", id), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		total += size
	}
	return total
}

func TestEvidenceRefusesAVMPackWhoseObjectsTogetherPassTheLimit(t *testing.T) {
	r, pad := paddedReceive(t, MaxEvidenceInputBytes+8)
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	total := 4*sentObjectBytes + r.size(t, pad, tree, gitOutput(t, r.checkout, "rev-parse", "HEAD:notes.txt"))
	_, err := r.e.vmEvidenceTree(context.Background(), baseRun, r.meta, r.store(t))
	if !errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("evidence of a pack counting %d bytes, %d of them in a blob no tree names: %v, want %v", total, MaxEvidenceInputBytes+8, err, ErrEvidenceStorageLimit)
	}
	if want := fmt.Sprintf("sent 4 objects counting %d bytes, %d for each object and the rest content the workspace repository does not have, over the limit of %d bytes", total, sentObjectBytes, MaxEvidenceInputBytes); !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not say %q", err, want)
	}
	if r.e.hasObject(context.Background(), r.store(t), pad) {
		t.Fatal("the store holds the padding of a refused pack")
	}
}

func TestEvidenceRefusesObjectsTheTreeDoesNotReach(t *testing.T) {
	r, pad := paddedReceive(t, 4096)
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	_, err := r.e.vmEvidenceTree(context.Background(), baseRun, r.meta, r.store(t))
	if !errors.Is(err, ErrInvalidObjectID) {
		t.Fatalf("evidence of tree %s padded with blob %s: %v, want %v", tree, pad, err, ErrInvalidObjectID)
	}
	if want := fmt.Sprintf("sent 1 objects that %s does not reach", tree); !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not say %q", err, want)
	}
	if r.e.hasObject(context.Background(), r.store(t), pad) || r.e.hasObject(context.Background(), r.store(t), tree) {
		t.Fatal("the store holds objects of a refused pack")
	}
}

func TestSnapshotRefusesObjectsItsTreeAndHeadDoNotReach(t *testing.T) {
	r, pad := paddedReceive(t, 4096)
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	_, err := r.e.checkVMSnapshot(context.Background(), 0, baseRun, r.meta, r.store(t), events.RunDiffPayload{Tree: tree, Head: head}, "")
	if !errors.Is(err, ErrInvalidObjectID) {
		t.Fatalf("snapshot padded with blob %s: %v, want %v", pad, err, ErrInvalidObjectID)
	}
	if want := fmt.Sprintf("sent 1 objects that %s or %s does not reach", tree, head); !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not say %q", err, want)
	}
	if r.e.hasObject(context.Background(), r.store(t), pad) {
		t.Fatal("the store holds the padding of a refused snapshot")
	}
}

func TestPublishRefusesObjectsTheHeadDoesNotReach(t *testing.T) {
	r, pad := paddedReceive(t, 4096)
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	_, err := r.e.publishVMHead(context.Background(), baseRun, baseRun, r.meta, head)
	if !errors.Is(err, ErrInvalidObjectID) {
		t.Fatalf("publish of %s padded with blob %s: %v, want %v", head, pad, err, ErrInvalidObjectID)
	}
	if want := fmt.Sprintf("sent 1 objects that %s does not reach", head); !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not say %q", err, want)
	}
	for _, dir := range []string{r.store(t), r.repo} {
		if r.e.hasObject(context.Background(), dir, pad) || r.e.hasObject(context.Background(), dir, head) {
			t.Fatalf("%s holds objects of a refused publish", dir)
		}
	}
}

func TestCommitRefusesObjectsItsTreeAndHeadDoNotReach(t *testing.T) {
	r, pad := paddedReceive(t, 4096)
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	head := gitOutput(t, r.checkout, "rev-parse", "HEAD")
	_, err := r.e.vmCommit(context.Background(), baseRun, "commit", domain.GitIdentity{}, nil)
	if !errors.Is(err, ErrInvalidObjectID) {
		t.Fatalf("commit padded with blob %s: %v, want %v", pad, err, ErrInvalidObjectID)
	}
	if want := fmt.Sprintf("sent 1 objects that %s or %s does not reach", tree, head); !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not say %q", err, want)
	}
	for _, dir := range []string{r.store(t), r.repo} {
		if r.e.hasObject(context.Background(), dir, pad) || r.e.hasObject(context.Background(), dir, head) {
			t.Fatalf("%s holds objects of a refused commit", dir)
		}
	}
}

func TestEvidenceRefusesMoreObjectsThanTheLimitAllowsFromTheIndex(t *testing.T) {
	r, _ := paddedReceive(t, 0)
	chargeEachObject(t, MaxEvidenceInputBytes/2)
	_, err := r.e.vmEvidenceTree(context.Background(), baseRun, r.meta, r.store(t))
	if !errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("evidence of 3 objects where 2 fit the limit: %v, want %v", err, ErrEvidenceStorageLimit)
	}
	if want := fmt.Sprintf("sent 3 objects, over the 2 that the limit of %d bytes allows at %d bytes for each object", MaxEvidenceInputBytes, MaxEvidenceInputBytes/2); !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not say %q", err, want)
	}
}

func TestEvidenceChargesEachObjectItsOverhead(t *testing.T) {
	r, _ := paddedReceive(t, 0)
	chargeEachObject(t, MaxEvidenceInputBytes/3)
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	total := 3*sentObjectBytes + r.size(t, tree, gitOutput(t, r.checkout, "rev-parse", "HEAD:notes.txt"))
	_, err := r.e.vmEvidenceTree(context.Background(), baseRun, r.meta, r.store(t))
	if !errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("evidence of 3 objects counting %d bytes: %v, want %v", total, err, ErrEvidenceStorageLimit)
	}
	if want := fmt.Sprintf("sent 3 objects counting %d bytes", total); !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not say %q", err, want)
	}
}

// The store's last snapshot tree names notes.txt, but the guest lacks that
// tree, so it sends notes.txt again, which the tree reaches only through
// that have.
func TestEvidenceAcceptsWhatAHaveTheGuestLacksReaches(t *testing.T) {
	r, _ := paddedReceive(t, 0)
	r.receive(t)
	store := r.store(t)
	notes := gitOutput(t, r.checkout, "rev-parse", "HEAD:notes.txt")
	cmd := exec.Command("git", "-C", store, "mktree")
	cmd.Stdin = strings.NewReader("100644 blob " + notes + "\tnotes.txt\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	last := strings.TrimSpace(string(out))
	gitOutput(t, store, "update-ref", snapshotPublishedRef, last)
	r.write(t, "more.txt", "after the last snapshot\n")
	r.commit(t, "more")
	tree, err := r.e.vmEvidenceTree(context.Background(), baseRun, r.meta, store)
	if err != nil {
		t.Fatalf("evidence from a guest that lacks the last snapshot tree %s: %v", last, err)
	}
	if got := gitOutput(t, store, "cat-file", "-p", tree+":more.txt"); got != "after the last snapshot" {
		t.Fatalf("more.txt of the received tree reads %q", got)
	}
}
