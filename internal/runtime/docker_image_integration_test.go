//go:build integration

package runtime

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func TestCommittedImageExportsStoredOwnersAndLabels(t *testing.T) {
	d := newTestDocker(t)
	ctx := t.Context()
	id := createContainer(t, d, Spec{Name: fmt.Sprintf("it-image-%d", time.Now().UnixNano()), Image: testImage, User: "0:0", Command: []string{"sleep", "3600"}})
	if err := d.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	code, _, stderr, err := d.Exec(ctx, id, []string{"/bin/sh", "-ec", "touch /shifted && chown 231072:231072 /shifted"}, "/")
	if err != nil || code != 0 {
		t.Fatalf("chown: exit %d, %v: %s", code, err, stderr)
	}
	pending, saved := "cloudfield-image-test-pending:one", "cloudfield-image-test:one"
	if commitErr := d.Commit(ctx, id, pending, map[string]string{"cloudfield.previous-image": "cloudfield-image-test:zero"}); commitErr != nil {
		t.Fatal(commitErr)
	}
	t.Cleanup(func() {
		_ = d.RemoveImage(context.Background(), pending)
		_ = d.RemoveImage(context.Background(), saved)
	})
	if tagImageErr := d.TagImage(ctx, pending, saved); tagImageErr != nil {
		t.Fatal(tagImageErr)
	}
	labels, err := d.ImageLabels(ctx, saved)
	if err != nil || labels["cloudfield.previous-image"] != "cloudfield-image-test:zero" {
		t.Fatalf("ImageLabels = %v, %v, want the committed label", labels, err)
	}
	if _, imageLabelsErr := d.ImageLabels(ctx, "cloudfield-image-test:missing"); !errors.Is(imageLabelsErr, ErrNotFound) {
		t.Fatalf("ImageLabels of a missing image = %v, want ErrNotFound", imageLabelsErr)
	}

	export, err := d.ExportImage(ctx, saved)
	if err != nil {
		t.Fatal(err)
	}
	var owner []int
	tr := tar.NewReader(export)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == "shifted" {
			owner = []int{h.Uid, h.Gid}
		}
	}
	if err := export.Close(); err != nil {
		t.Fatal(err)
	}
	if len(owner) != 2 || owner[0] != 231072 || owner[1] != 231072 {
		t.Fatalf("exported owner of /shifted = %v, want 231072:231072", owner)
	}
	if _, err := d.cli.ContainerInspect(ctx, string(ExportContainer("cloudfield-image-test")), client.ContainerInspectOptions{}); err == nil {
		t.Fatal("the export container outlived Close")
	}
}

// TestUntaggedImagesAreFoundByTheirContainersLabels commits containers
// without a tag: each image has no name and carries its container's labels.
func TestUntaggedImagesAreFoundByTheirContainersLabels(t *testing.T) {
	d := newTestDocker(t)
	ctx := t.Context()
	key := fmt.Sprintf("terminal:it-untagged-%d", time.Now().UnixNano())
	commit := func(container, reference string) string {
		t.Helper()
		result, err := d.cli.ContainerCommit(ctx, container, client.ContainerCommitOptions{Reference: reference})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.RemoveImage(context.Background(), result.ID) })
		return result.ID
	}
	unmanaged := func(image string) string {
		t.Helper()
		created, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{Config: &container.Config{Image: image, Cmd: []string{"/bin/true"}}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Destroy(context.Background(), ID(created.ID)) })
		return created.ID
	}
	terminal := string(createContainer(t, d, Spec{Name: fmt.Sprintf("it-untagged-%d", time.Now().UnixNano()), Image: testImage, Command: []string{"sleep", "3600"}, CreationKey: key}))
	untagged := commit(terminal, "")
	tagged := fmt.Sprintf("cloudfield-untagged-test:%d", time.Now().UnixNano())
	commit(terminal, tagged)
	t.Cleanup(func() { _ = d.RemoveImage(context.Background(), tagged) })
	commit(string(createContainer(t, d, Spec{Name: fmt.Sprintf("it-untagged-other-%d", time.Now().UnixNano()), Image: testImage, Command: []string{"sleep", "3600"}, CreationKey: key + "-other"})), "")
	commit(unmanaged(testImage), "")

	ids, err := d.ListUntaggedImages(ctx, key)
	if err != nil || !slices.Equal(ids, []string{untagged}) {
		t.Fatalf("ListUntaggedImages = %v, %v, want only %s", ids, err, untagged)
	}

	user := unmanaged(untagged)
	if err := d.RemoveImage(ctx, untagged); !cerrdefs.IsConflict(err) {
		t.Fatalf("RemoveImage of an image a stopped container uses = %v, want a conflict", err)
	}
	if err := d.Destroy(ctx, ID(user)); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveImage(ctx, untagged); err != nil {
		t.Fatal(err)
	}
	if exists, err := d.ImageExists(ctx, untagged); err != nil || exists {
		t.Fatalf("the untagged image after its removal: exists=%v, %v", exists, err)
	}
	if ids, err := d.ListUntaggedImages(ctx, key); err != nil || len(ids) != 0 {
		t.Fatalf("ListUntaggedImages after the removal = %v, %v, want none", ids, err)
	}
	if exists, err := d.ImageExists(ctx, tagged); err != nil || !exists {
		t.Fatalf("the tagged image of the same container: exists=%v, %v", exists, err)
	}
}
