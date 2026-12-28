package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/distribution/reference"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const localImageRepo = "cloudfield/"

// LocalOnlyImage reports whether ref names an image Cloudfield built on this
// host, which no registry has.
func LocalOnlyImage(ref string) bool {
	return strings.HasPrefix(ref, localImageRepo)
}

// ImageAlias is a session image this server's signed release manifest
// publishes under two names at one registry digest: Name, which the server
// runs, and Legacy, the cloudfield-* name an older start or release runs.
type ImageAlias struct{ Name, Legacy, Digest string }

// ImageAliasOf returns the alias in aliases whose Name is ref.
func ImageAliasOf(aliases []ImageAlias, ref string) (ImageAlias, bool) {
	i := slices.IndexFunc(aliases, func(a ImageAlias) bool { return a.Name == ref })
	if i < 0 {
		return ImageAlias{}, false
	}
	return aliases[i], true
}

// LegacyAtDigest is the Legacy repository at the approved digest, so a pull
// of it cannot bring in another image than the one the manifest signed.
func (a ImageAlias) LegacyAtDigest() (string, error) {
	named, err := reference.ParseNormalizedNamed(a.Legacy)
	if err != nil {
		return "", fmt.Errorf("runtime: image reference %s: %w", a.Legacy, err)
	}
	return reference.TrimNamed(named).String() + "@" + a.Digest, nil
}

// ReasonTailRunes is how many runes at the end of a long session failure
// reason the scheduler keeps; a scheduler test holds it to that.
const ReasonTailRunes = 149

// BothFailed is the error when a.Name failed with cause and the twin at the
// digest with err. Its end, sized to the kept end of a session's reason,
// repeats the new ref, the old repository and why the new name failed.
func (a ImageAlias) BothFailed(cause, err error) error {
	paths := []string{a.Name, a.Legacy}
	for i, ref := range paths {
		if named, perr := reference.ParseNormalizedNamed(ref); perr == nil {
			paths[i] = reference.Path(named)
		}
	}
	short := "in short: " + keepEnd(a.Name, 46) + ", old " + keepEnd(path.Base(paths[1]), 20) +
		"@" + a.Digest[:min(len(a.Digest), len("sha256:")+12)] + "; new: "
	first := []rune(ownWords(cause, paths))
	if room := ReasonTailRunes - utf8.RuneCountInString(short); len(first) > room {
		first = append(first[:room-1], '…')
	}
	return fmt.Errorf("%w; the old name at the same digest failed too: %w; %s", cause, err, short+string(first))
}

func keepEnd(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return "…" + string(r[len(r)-n+1:])
	}
	return s
}

// ownWords is err without the parts that are wrappers or name the image.
func ownWords(err error, paths []string) string {
	var kept []string
	for part := range strings.SplitSeq(err.Error(), ": ") {
		if !slices.Contains([]string{"runtime", "vmimage", "Error response from daemon"}, part) &&
			!slices.ContainsFunc(paths, func(p string) bool { return strings.Contains(part, p) }) {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return err.Error()
	}
	return strings.Join(kept, ": ")
}

// pullLegacyAtDigest makes a.Name available from a.Legacy pulled at the
// approved digest after the pull of a.Name failed with cause.
func (d *Docker) pullLegacyAtDigest(ctx context.Context, a ImageAlias, cause error) error {
	legacy, err := a.LegacyAtDigest()
	if err == nil {
		err = d.pullRef(ctx, legacy)
	}
	if err != nil {
		return a.BothFailed(cause, err)
	}
	if err = d.TagImage(ctx, legacy, a.Name); err != nil {
		return fmt.Errorf("%w; the old name at the same digest pulled but was not tagged: %w", cause, err)
	}
	slog.Error("runtime: pull of the new image name failed; the old name at the same digest is used instead", "image", a.Name, "used", legacy, "error", cause)
	return d.keepLegacyName(ctx, a.Name)
}

// keepLegacyName tags the local image of an approved alias's Name as its
// Legacy name when that is missing, so a later start that cannot read the
// release manifest, and so asks for Legacy, finds it without a pull.
func (d *Docker) keepLegacyName(ctx context.Context, ref string) error {
	a, ok := ImageAliasOf(d.aliases, ref)
	if !ok {
		return nil
	}
	if exists, err := d.ImageExists(ctx, a.Legacy); exists || err != nil {
		return err
	}
	_, err := d.tagAtDigest(ctx, a.Name, a.Legacy, a.Digest)
	return err
}

// tagAtDigest tags source as target when source was pulled at digest. The
// manifest lists the digest a registry serves for the tag, which Docker
// records in RepoDigests on a pull; the image ID is another digest.
func (d *Docker) tagAtDigest(ctx context.Context, source, target, digest string) (bool, error) {
	info, err := d.cli.ImageInspect(ctx, source)
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("runtime: inspect image %s: %w", source, err)
	}
	if !slices.ContainsFunc(info.RepoDigests, func(r string) bool { return strings.HasSuffix(r, "@"+digest) }) {
		return false, nil
	}
	return true, d.TagImage(ctx, source, target)
}

// ImageID returns the ID of the local image ref names now, which Inspect
// reports as the ImageID of a container created from ref.
func (d *Docker) ImageID(ctx context.Context, ref string) (string, error) {
	info, err := d.cli.ImageInspect(ctx, ref)
	if err != nil {
		return "", fmt.Errorf("runtime: inspect image %s: %w", ref, err)
	}
	return info.ID, nil
}

// ImageExists reports whether the daemon holds ref locally, without pulling.
func (d *Docker) ImageExists(ctx context.Context, ref string) (bool, error) {
	_, err := d.cli.ImageInspect(ctx, ref)
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("runtime: inspect image %s: %w", ref, err)
	}
	return true, nil
}

// Commit snapshots a container as a tagged image without inheriting its
// interactive shell command. It keeps the user of the image the container
// was created from, not the unprivileged one it ran as: the image's user
// decides where the home is mounted, which must not move when an
// environment is saved. labels replace the labels of the same keys the
// container inherited from its image.
func (d *Docker) Commit(ctx context.Context, id ID, tag string, labels map[string]string) error {
	info, err := d.cli.ContainerInspect(ctx, string(id), client.ContainerInspectOptions{})
	if err != nil {
		return fmt.Errorf("runtime: inspect container %s: %w", id, err)
	}
	user, err := d.ImageUser(ctx, info.Container.Image)
	if err != nil {
		return err
	}
	changes := []string{"CMD []", "ENTRYPOINT []", "USER " + cmp.Or(user, "0:0")}
	for _, key := range slices.Sorted(maps.Keys(labels)) {
		changes = append(changes, fmt.Sprintf("LABEL %s=%q", key, labels[key]))
	}
	_, err = d.cli.ContainerCommit(ctx, string(id), client.ContainerCommitOptions{
		Reference: tag,
		Changes:   changes,
	})
	if err != nil {
		return fmt.Errorf("runtime: commit container %s as %s: %w", id, tag, err)
	}
	return nil
}

// ListImageTags returns every local tag whose repository is repo.
func (d *Docker) ListImageTags(ctx context.Context, repo string) ([]string, error) {
	list, err := d.cli.ImageList(ctx, client.ImageListOptions{
		Filters: make(client.Filters).Add("reference", repo+":*"),
	})
	if err != nil {
		return nil, fmt.Errorf("runtime: list images %s: %w", repo, err)
	}
	var tags []string
	for _, summary := range list.Items {
		for _, tag := range summary.RepoTags {
			if strings.HasPrefix(tag, repo+":") {
				tags = append(tags, tag)
			}
		}
	}
	return tags, nil
}

func (d *Docker) TagImage(ctx context.Context, source, target string) error {
	if _, err := d.cli.ImageTag(ctx, client.ImageTagOptions{Source: source, Target: target}); err != nil {
		return fmt.Errorf("runtime: tag image %s as %s: %w", source, target, err)
	}
	return nil
}

// SaveImage streams `docker save` of a local image.
func (d *Docker) SaveImage(ctx context.Context, ref string) (io.ReadCloser, error) {
	rc, err := d.cli.ImageSave(ctx, []string{ref})
	if err != nil {
		return nil, fmt.Errorf("runtime: save image %s: %w", ref, err)
	}
	return rc, nil
}

// ImageLabels returns the labels of a local image; a missing image is
// ErrNotFound.
func (d *Docker) ImageLabels(ctx context.Context, ref string) (map[string]string, error) {
	info, err := d.cli.ImageInspect(ctx, ref)
	if cerrdefs.IsNotFound(err) {
		return nil, fmt.Errorf("runtime: inspect image %s: %w", ref, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("runtime: inspect image %s: %w", ref, err)
	}
	if info.Config == nil {
		return nil, nil
	}
	return info.Config.Labels, nil
}

// ExportContainer is the container ExportImage reads an image of repo
// through. Exports of one repository must not overlap; the next export, or
// a Destroy of this name, removes one a crash left behind.
func ExportContainer(repo string) ID {
	return ID("cloudfield-image-check-" + strings.ReplaceAll(repo, "/", "-"))
}

// ExportImage streams the filesystem of a local image as a tar, read through
// a container that is never started and is removed on Close.
func (d *Docker) ExportImage(ctx context.Context, ref string) (io.ReadCloser, error) {
	repo, _, _ := strings.Cut(ref, ":")
	name := ExportContainer(repo)
	if err := d.Destroy(ctx, name); err != nil {
		return nil, err
	}
	// A saved image carries the labels of the container it was committed
	// from; an empty creation key keeps FindByCreationKey from finding this
	// container in place of that one.
	created, err := d.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: string(name),
		Config: &container.Config{
			Image:  ref,
			Cmd:    []string{"/bin/true"},
			Labels: map[string]string{labelManaged: "true", labelCreationKey: "", labelFingerprint: ""},
		},
		HostConfig: &container.HostConfig{NetworkMode: "none"},
	})
	if err != nil {
		return nil, fmt.Errorf("runtime: create container to export image %s: %w", ref, err)
	}
	id := ID(created.ID)
	destroy := func() error {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return d.Destroy(cleanupCtx, id)
	}
	export, err := d.cli.ContainerExport(ctx, string(id), client.ContainerExportOptions{})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("runtime: export image %s: %w", ref, err), destroy())
	}
	return &imageExport{ReadCloser: export, destroy: destroy}, nil
}

type imageExport struct {
	io.ReadCloser
	destroy func() error
}

func (e *imageExport) Close() error {
	return errors.Join(e.ReadCloser.Close(), e.destroy())
}

// RemoveImage untags a local image, or deletes one no tag names by its ID.
// Removing a missing one is harmless.
func (d *Docker) RemoveImage(ctx context.Context, tag string) error {
	_, err := d.cli.ImageRemove(ctx, tag, client.ImageRemoveOptions{PruneChildren: true})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("runtime: remove image %s: %w", tag, err)
	}
	return nil
}

// ListUntaggedImages matches the labels a commit copies from its container,
// which only an image built from such a commit also carries.
func (d *Docker) ListUntaggedImages(ctx context.Context, key string) ([]string, error) {
	list, err := d.cli.ImageList(ctx, client.ImageListOptions{
		Filters: make(client.Filters).Add("label", labelManaged+"=true", labelCreationKey+"="+key),
	})
	if err != nil {
		return nil, fmt.Errorf("runtime: list untagged images of %s: %w", key, err)
	}
	var ids []string
	for _, summary := range list.Items {
		if len(summary.RepoTags) == 0 && len(summary.RepoDigests) == 0 {
			ids = append(ids, summary.ID)
		}
	}
	return ids, nil
}

// ImageCacheEnvironment returns the image's CacheEnvironment. ImageUser has
// already ensured the image is local before the scheduler assembles its plan.
func (d *Docker) ImageCacheEnvironment(ctx context.Context, ref string) (map[string]string, error) {
	info, err := d.cli.ImageInspect(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("runtime: inspect image cache environment: %w", err)
	}
	if info.Config == nil {
		return map[string]string{}, nil
	}
	return CacheEnvironment(info.Config.Env), nil
}

// CacheEnvironment picks from an image's environment only the tool-cache and
// global-install settings whose image defaults must survive Cloudfield's
// defaults. It never returns unrelated image environment, which may hold
// credentials.
func CacheEnvironment(imageEnv []string) map[string]string {
	env := make(map[string]string)
	for _, pair := range imageEnv {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		switch key {
		case "npm_config_cache", "PIP_CACHE_DIR", "UV_CACHE_DIR", "GOCACHE", "GOMODCACHE", "BUN_INSTALL_CACHE_DIR", "YARN_CACHE_FOLDER", "npm_config_store_dir",
			"NPM_CONFIG_PREFIX", "npm_config_prefix", "CARGO_INSTALL_ROOT":
			env[key] = value
		}
	}
	return env
}
