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

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// paddingGuest is packingGuest whose pack also holds the objects pad names,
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
		revs.WriteString("^" + id + "\n")
	}
	list := exec.Command("git", "-C", g.checkout, "rev-list", "--objects", "--no-object-names", "--stdin")
	list.Stdin = strings.NewReader(revs.String())
	listed, err := list.Output()
	if err != nil {
		return err
	}
	cmd := exec.Command("git", "-C", g.checkout, "pack-objects", "--stdout", "--quiet")
	cmd.Stdin = strings.NewReader(string(listed) + strings.Join(*g.pad, "\n") + "\n")
	pack, err := cmd.Output()
	if err != nil {
		return err
	}
	return stream.Send(&guestpb.Chunk{Data: pack})
}

// paddedReceive is started with a VM whose guest is older than Counted and
// pads its pack with a blob of padBytes that no tree names, returned too.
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
	path := filepath.Join(t.TempDir(), "pad.bin")
	bigFile(t, path, 7, padBytes)
	pad = append(pad, gitOutput(t, r.checkout, "hash-object", "-w", path))
	return r, pad[0]
}

func TestEvidenceRefusesAVMPackWhoseObjectsTogetherPassTheLimit(t *testing.T) {
	r, pad := paddedReceive(t, MaxEvidenceInputBytes+8)
	tree := gitOutput(t, r.checkout, "rev-parse", "HEAD^{tree}")
	var total uint64
	for _, id := range []string{pad, tree, gitOutput(t, r.checkout, "rev-parse", "HEAD:notes.txt")} {
		size, err := strconv.ParseUint(gitOutput(t, r.checkout, "cat-file", "-s", id), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		total += size
	}
	_, err := r.e.vmEvidenceTree(context.Background(), baseRun, r.meta, r.store(t))
	if !errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("evidence of a pack of %d bytes, %d of them in a blob no tree names: %v, want %v", total, MaxEvidenceInputBytes+8, err, ErrEvidenceStorageLimit)
	}
	if want := fmt.Sprintf("4 objects holding %d bytes the workspace repository does not have, over the limit of %d bytes", total, MaxEvidenceInputBytes); !strings.Contains(err.Error(), want) {
		t.Fatalf("refusal %q does not say %q", err, want)
	}
	if r.e.hasObject(context.Background(), r.store(t), pad) {
		t.Fatal("the store holds the padding of a refused pack")
	}
}

func TestEvidenceKeepsOnlyWhatTheTreeNames(t *testing.T) {
	r, pad := paddedReceive(t, 4096)
	tree, err := r.e.vmEvidenceTree(context.Background(), baseRun, r.meta, r.store(t))
	if err != nil {
		t.Fatal(err)
	}
	if got := gitOutput(t, r.store(t), "cat-file", "-p", tree+":notes.txt"); got != "a change" {
		t.Fatalf("notes.txt of the received tree reads %q", got)
	}
	if r.e.hasObject(context.Background(), r.store(t), pad) {
		t.Fatalf("the store holds blob %s, which the evidence tree %s does not name", pad, tree)
	}
}
