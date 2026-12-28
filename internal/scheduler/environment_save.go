package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/distribution/reference"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ErrTerminalNotRunning reports that an environment save needs an open terminal.
var ErrTerminalNotRunning = errors.New("terminal: environment terminal is not running; open it first")

func memberImageRepo(member domain.MemberID) string {
	return "cloudfield/member-" + string(member)
}

// pendingImageRepo holds a save until its check passes, so a rejected image
// whose removal failed never sits among the member's images.
func pendingImageRepo(member domain.MemberID) string {
	return "cloudfield/pending-member-" + string(member)
}

func (s *Scheduler) SaveEnvironment(ctx context.Context, member domain.MemberID) (string, error) {
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	unlockCaches := func() {}
	if s.cfg.Homes != nil {
		unlockCaches = sync.OnceFunc(s.cfg.Homes.LockCaches(member))
		defer func() { unlockCaches() }()
		if err := s.cfg.Homes.EnsureCacheMetadata(member, "terminal"); err != nil {
			return "", fmt.Errorf("scheduler: preserve saved image cleanup owner: %w", err)
		}
	}

	sup := s.lookupLiveTerminal(member)
	if sup == nil {
		return "", fmt.Errorf("%w: open it with `cloudfield terminal` (or the dashboard), check your changes are there, then save", ErrTerminalNotRunning)
	}
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return "", fmt.Errorf("scheduler: get member to save environment: %w", err)
	}
	starting, _, err := s.sessionImage(ctx, m)
	if err != nil {
		return "", fmt.Errorf("scheduler: save environment: %w", err)
	}
	// A terminal created from one of the member's images, such as one that
	// fell back, proves that image starts: it is the new image's previous
	// one even after a restart forgot the fallback. A terminal on the
	// standard image proves nothing about the member's images.
	info, err := s.cfg.Runtime.Inspect(ctx, sup.containerID)
	if err != nil {
		return "", fmt.Errorf("scheduler: save environment: inspect the terminal: %w", err)
	}
	labels := map[string]string{previousImageLabel: starting}
	// Both runtimes keep the labels of the image a terminal started from,
	// so a save from a saved image carries its standard-image labels on.
	if isMemberImage(member, info.Image) {
		labels[previousImageLabel] = info.Image
	} else {
		labels[standardImageLabel] = info.Image
		if info.ImageID != "" {
			labels[standardImageIDLabel] = info.ImageID
		}
	}
	name := strings.ToLower(rand.Text())
	pending, tag := pendingImageRepo(member)+":"+name, memberImageRepo(member)+":"+name
	if err := s.cfg.Runtime.Commit(ctx, sup.containerID, pending, labels); err != nil {
		return "", fmt.Errorf("scheduler: save environment: %w", err)
	}
	// Launches by this member, or on their account, need the cache lock;
	// the check can take minutes. The terminal lock keeps other saves,
	// resets and sweeps of this member out.
	unlockCaches()
	checkErr := s.checkSavedImage(ctx, pending, info.User)
	if s.cfg.Homes != nil {
		unlockCaches = sync.OnceFunc(s.cfg.Homes.LockCaches(member))
	}
	if checkErr != nil {
		current := "the standard image"
		if starting != "" {
			current = "your saved image " + starting
		}
		problem := "could not be checked"
		if _, ok := errors.AsType[*errImageOwners](checkErr); ok || errors.Is(checkErr, runtime.ErrUnstartableImage) {
			problem = "would not start"
		}
		err := fmt.Errorf("scheduler: save environment: nothing was saved, because the committed image %s: %w. Your environment and its unsaved changes are kept, and new sessions still start from %s. Run cloudfield env save again; if it fails the same way, see \"Saved image checks\" in docs/environments.md", problem, checkErr, current)
		if removeErr := s.cfg.Runtime.RemoveImage(context.WithoutCancel(ctx), pending); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("scheduler: remove the unusable image: %w", removeErr))
		}
		return "", err
	}
	if err := s.cfg.Runtime.TagImage(ctx, pending, tag); err != nil {
		return "", fmt.Errorf("scheduler: save environment: %w", err)
	}
	if err := s.cfg.Store.UpdateMemberImage(ctx, member, tag); err != nil {
		return "", fmt.Errorf("scheduler: save environment: persist image: %w", err)
	}
	s.changeEnvironment(member)
	s.sweepMemberImages(ctx, member, tag)
	return tag, nil
}

// ResetEnvironment destroys the environment terminal's container, unsaved changes included, and returns the member to the standard image.
func (s *Scheduler) ResetEnvironment(ctx context.Context, member domain.MemberID) error {
	lock := s.terminalLock(member)
	lock.Lock()
	defer lock.Unlock()
	return s.resetEnvironmentLocked(ctx, member)
}

func (s *Scheduler) resetEnvironmentLocked(ctx context.Context, member domain.MemberID) error {
	if s.cfg.Homes != nil {
		unlock := s.cfg.Homes.LockCaches(member)
		defer unlock()
		if err := s.cfg.Homes.EnsureCacheMetadata(member, "terminal"); err != nil {
			return fmt.Errorf("scheduler: preserve saved image cleanup owner: %w", err)
		}
	}

	if _, err := s.cfg.Store.GetMember(ctx, member); err != nil {
		return fmt.Errorf("scheduler: get member to reset environment: %w", err)
	}
	if err := s.stopTerminalLocked(ctx, member); err != nil {
		return fmt.Errorf("scheduler: reset environment: %w", err)
	}
	if _, err := s.destroyKeptTerminalLocked(ctx, member, false); err != nil {
		return fmt.Errorf("scheduler: reset environment: %w", err)
	}
	if s.cfg.Homes != nil {
		if err := s.cfg.Homes.TouchCache(member, "terminal"); err != nil {
			return fmt.Errorf("scheduler: record environment cache release: %w", err)
		}
	}
	if err := s.cfg.Store.UpdateMemberImage(ctx, member, ""); err != nil {
		return fmt.Errorf("scheduler: reset environment: clear image: %w", err)
	}
	s.changeEnvironment(member)
	s.sweepMemberImages(ctx, member, "")
	return nil
}

// sweepMemberImages runs under terminalLock then the member cache lock, like
// periodic maintenance. Every current reference is protected, not just keep.
func (s *Scheduler) sweepMemberImages(ctx context.Context, member domain.MemberID, keep string) {
	refs, err := s.currentImageReferences(ctx)
	if err == nil {
		refs[keep] = true
		err = s.removeObsoleteMemberImages(ctx, member, refs)
	}
	if err != nil {
		slog.Warn("scheduler: clean member environment images", "member", member, "error", err)
	}
	if s.cfg.Homes != nil {
		message := ""
		if err != nil {
			message = "Saved image cleanup failed; automatic retry pending"
		}
		if metaErr := s.cfg.Homes.SetCacheImageCleanupError(member, message); metaErr != nil {
			slog.Warn("scheduler: preserve image cleanup status", "member", member, "error", metaErr)
		}
	}
}

func (s *Scheduler) currentImageReferences(ctx context.Context) (map[string]bool, error) {
	refs, err := s.storedImageReferences(ctx)
	if err != nil {
		return nil, err
	}
	for _, image := range []string{s.cfg.StandardImage, s.cfg.DefaultStandardImage, s.cfg.BrowserImage, s.cfg.DefaultBrowserImage} {
		refs[image] = true
	}
	return refs, nil
}

// storedImageReferences are the images this server's members, terminal
// records and kept terminal containers use.
func (s *Scheduler) storedImageReferences(ctx context.Context) (map[string]bool, error) {
	refs := map[string]bool{}
	members, err := s.cfg.Store.ListMembers(ctx)
	if err != nil {
		return nil, err
	}
	for _, member := range members {
		refs[member.Image] = true
		// A kept container pins the tag it was created from; Docker refuses to
		// remove that tag while the container exists.
		if cid, err := s.cfg.Runtime.FindByCreationKey(ctx, terminalCreationKey(member.ID)); err == nil {
			info, inspectErr := s.cfg.Runtime.Inspect(ctx, cid)
			if inspectErr != nil && !errors.Is(inspectErr, runtime.ErrNotFound) {
				return nil, inspectErr
			}
			refs[info.Image] = true
		} else if !errors.Is(err, runtime.ErrNotFound) {
			return nil, err
		}
		terminal, err := s.cfg.Store.GetTerminal(ctx, member.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if terminal != nil {
			refs[terminal.Image] = true
		}
	}
	s.mu.Lock()
	for _, terminal := range s.terminals {
		refs[terminal.image] = true
	}
	s.mu.Unlock()
	return refs, nil
}

func (s *Scheduler) removeObsoleteMemberImages(ctx context.Context, member domain.MemberID, refs map[string]bool) error {
	repo := memberImageRepo(member)
	tags, err := s.cfg.Runtime.ListImageTags(ctx, repo)
	if err != nil {
		return err
	}
	m, err := s.cfg.Store.GetMember(ctx, member)
	switch {
	case err == nil:
		previous, previousErr := s.previousImage(ctx, m.Image)
		if previousErr != nil {
			return previousErr
		}
		refs[previous] = true
	case !errors.Is(err, store.ErrNotFound):
		return err
	}
	// Sweeps hold the terminal lock, so no save is checking an image now.
	if err = s.cfg.Runtime.Destroy(ctx, runtime.ExportContainer(pendingImageRepo(member))); err != nil {
		return err
	}
	pending, err := s.cfg.Runtime.ListImageTags(ctx, pendingImageRepo(member))
	if err != nil {
		return err
	}
	// A saved image that lost its tag still carries its terminal's creation key.
	untagged, err := s.cfg.Runtime.ListUntaggedImages(ctx, terminalCreationKey(member))
	if err != nil {
		return err
	}
	var failures []error
	// Docker refuses to remove an image a container uses. That is no
	// failure: the sweep after that container is gone removes the image.
	remove := func(image string) {
		if err := s.cfg.Runtime.RemoveImage(ctx, image); err != nil && !cerrdefs.IsConflict(err) {
			failures = append(failures, err)
		}
	}
	for _, tag := range append(tags, pending...) {
		if refs[tag] || !strings.HasPrefix(tag, repo+":") && !strings.HasPrefix(tag, pendingImageRepo(member)+":") {
			continue
		}
		remove(tag)
	}
	for _, id := range untagged {
		remove(id)
	}
	return errors.Join(failures...)
}

// imageRecordFile, under the state directory, lists one tag per line: the
// default standard image tags this server ran and the default browser tags
// Docker created a companion from for it.
const imageRecordFile = "default-images"

// recordingBrowserRuntime records the default browser tag once Docker has
// created a companion from it. A companion in a session VM runs from the
// browser disk the VM booted with, not from the Docker tag.
type recordingBrowserRuntime struct {
	runtime.Runtime
	runtime.BrowserRuntime
	s *Scheduler
}

func (s *Scheduler) browserRuntime() runtime.Runtime {
	if browserRuntime, ok := s.cfg.Runtime.(runtime.BrowserRuntime); ok {
		return recordingBrowserRuntime{Runtime: s.cfg.Runtime, BrowserRuntime: browserRuntime, s: s}
	}
	return s.cfg.Runtime
}

func (r recordingBrowserRuntime) CreateBrowser(ctx context.Context, spec runtime.BrowserSpec) (runtime.ID, error) {
	id, err := r.BrowserRuntime.CreateBrowser(ctx, spec)
	if err != nil {
		return id, err
	}
	s := r.s
	if _, inVM := s.saver(spec.RunContainer); inVM || spec.Image != s.cfg.DefaultBrowserImage || !releaseTagged(spec.Image) {
		return id, nil
	}
	s.imageRecordMu.Lock()
	defer s.imageRecordMu.Unlock()
	tags, data, missing, recordErr := s.readImageRecord(ctx, sessionImageRepos(imageRepo(s.cfg.DefaultStandardImage)))
	if recordErr != nil {
		slog.Warn("scheduler: the image record cannot be used; the browser image is not recorded", "tag", spec.Image, "error", recordErr)
		return id, nil
	}
	s.writeImageRecord(s.withLegacyName(tags, spec.Image), data, missing)
	return id, nil
}

// withLegacyName appends ref and the Legacy name the runtime keeps beside an
// approved alias, so a later sweep removes both.
func (s *Scheduler) withLegacyName(tags []string, ref string) []string {
	if legacy := s.legacyImageName(ref); legacy != ref {
		tags = append(tags, legacy)
	}
	return append(tags, ref)
}

// legacyImageName is the Legacy name of the approved alias named image, which
// is this server's default and runs under either name across its starts, or
// image itself.
func (s *Scheduler) legacyImageName(image string) string {
	if a, ok := runtime.ImageAliasOf(s.cfg.ImageAliases, image); ok {
		return a.Legacy
	}
	return image
}

// vmImageStore is a runtime with its own image store under this server's
// data directory, as the VM runtime has; no other server uses its tags.
type vmImageStore interface {
	VMImageTags(repo string) ([]string, error)
	UntagVMImage(tag string) error
}

// readImageRecord returns the tags in imageRecordFile and the file's content.
// A missing record is seeded from this server's stored references in repos.
// Every line must be a tagged image reference
// with no digest; otherwise, or when the file cannot be read, it returns an
// error and nothing may be removed.
func (s *Scheduler) readImageRecord(ctx context.Context, repos []string) (tags []string, data string, missing bool, err error) {
	path := filepath.Join(s.cfg.StateDir, imageRecordFile)
	raw, err := os.ReadFile(path)
	if missing = errors.Is(err, os.ErrNotExist); err != nil && !missing {
		return nil, "", false, err
	}
	data = string(raw)
	if lines := strings.TrimSuffix(data, "\n"); lines != "" {
		for i, line := range strings.Split(lines, "\n") {
			ref, parseErr := reference.ParseNormalizedNamed(line)
			_, tagged := ref.(reference.Tagged)
			_, digested := ref.(reference.Digested)
			if parseErr != nil || !tagged || digested {
				return nil, "", false, fmt.Errorf("%s line %d %q is not a tagged image reference", path, i+1, line)
			}
			tags = append(tags, line)
		}
	}
	if !missing {
		return tags, data, false, nil
	}
	stored, err := s.storedImageReferences(ctx)
	if err != nil {
		return nil, "", true, fmt.Errorf("seed %s: %w", path, err)
	}
	for tag := range stored {
		if slices.Contains(repos, imageRepo(tag)) {
			tags = append(tags, tag)
		}
	}
	return tags, data, true, nil
}

// writeImageRecord writes tags, sorted and once each, when they differ from
// data or the record was missing.
func (s *Scheduler) writeImageRecord(tags []string, data string, missing bool) {
	slices.Sort(tags)
	record := ""
	for _, tag := range slices.Compact(tags) {
		record += tag + "\n"
	}
	if !missing && record == data {
		return
	}
	if err := s.writeImageRecordFile([]byte(record)); err != nil {
		slog.Warn("scheduler: write the image record", "error", err)
	}
}

func (s *Scheduler) writeImageRecordFile(data []byte) error {
	if err := os.MkdirAll(s.cfg.StateDir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.cfg.StateDir)
	if err != nil {
		return err
	}
	defer root.Close() //nolint:errcheck // read-only handle on a directory
	return writeFileAtomic(root, imageRecordFile, data)
}

// sweepUnusedImages untags the default standard and browser image tags
// nothing references any more, so the images a server upgrade replaced do not
// stay on disk. A VM runtime's own image store loses every such tag. Another
// server on the same Docker daemon runs tags of the same repositories, so
// only tags in imageRecordFile are removed from Docker. The standard tag is
// recorded while it is this server's default and its --standard-image. A
// record that cannot be read or parsed stops the Docker sweep until a person
// removes it. Only the default
// repositories are swept, each under its cloudfield-* and cloudfield-* name. The
// two names of one version are one image: both stay while either is used and
// go together. A browser image pinned by --browser-image (a tag,
// digest or image ID) stops the browser sweep, since removing the last tag of
// a pinned ID deletes the image, and a source build's browser image is built
// locally, not pulled. Docker refuses to remove an image a container uses;
// that tag stays recorded until a later sweep.
func (s *Scheduler) sweepUnusedImages(ctx context.Context) {
	repo := imageRepo(s.cfg.DefaultStandardImage)
	standardRepos := sessionImageRepos(repo)
	repos := slices.Clone(standardRepos)
	if s.cfg.BrowserImage == s.cfg.DefaultBrowserImage && releaseTagged(s.cfg.DefaultBrowserImage) {
		repos = append(repos, sessionImageRepos(imageRepo(s.cfg.DefaultBrowserImage))...)
	}
	refs, err := s.currentImageReferences(ctx)
	if err != nil {
		slog.Warn("scheduler: list image references", "error", err)
		return
	}
	if vms, ok := s.cfg.Runtime.(vmImageStore); ok {
		for _, vmRepo := range repos {
			if vmRepo == "" {
				continue
			}
			tags, listErr := vms.VMImageTags(vmRepo)
			if listErr != nil {
				slog.Warn("scheduler: list image tags", "repo", vmRepo, "error", listErr)
				continue
			}
			for _, tag := range tags {
				if twin := twinImage(tag); refs[tag] || twin != "" && refs[twin] {
					continue
				}
				if untagErr := vms.UntagVMImage(tag); untagErr != nil {
					slog.Warn("scheduler: remove unused image", "tag", tag, "error", untagErr)
				}
			}
		}
	}
	if repo == "" {
		return
	}
	s.imageRecordMu.Lock()
	defer s.imageRecordMu.Unlock()
	recorded, data, missing, err := s.readImageRecord(ctx, standardRepos)
	if err != nil {
		slog.Warn("scheduler: the image record cannot be used; no Docker image is swept", "error", err)
		return
	}
	if s.cfg.StandardImage == s.cfg.DefaultStandardImage {
		recorded = s.withLegacyName(recorded, s.cfg.StandardImage)
	}
	slices.Sort(recorded)
	recorded = slices.Compact(recorded)
	kept := make([]string, 0, len(recorded))
	done := map[string]bool{}
	for _, tag := range recorded {
		if done[tag] {
			continue
		}
		names := []string{tag}
		twin := twinImage(tag)
		if slices.Contains(recorded, twin) {
			names = append(names, twin)
		}
		for _, name := range names {
			done[name] = true
		}
		used := refs[tag] || twin != "" && refs[twin]
		if used || !slices.Contains(repos, imageRepo(tag)) || !s.removeImageNames(ctx, names) {
			kept = append(kept, names...)
		}
	}
	s.writeImageRecord(kept, data, missing)
}

// removeImageNames removes the recorded names of one image together. Docker
// untags a used image's name while another names it and refuses only the
// last, so on a refusal the names removed before it are tagged back.
func (s *Scheduler) removeImageNames(ctx context.Context, names []string) bool {
	for i, name := range names {
		err := s.cfg.Runtime.RemoveImage(ctx, name)
		if err == nil {
			continue
		}
		if !cerrdefs.IsConflict(err) {
			slog.Warn("scheduler: remove unused image", "tag", name, "error", err)
		}
		for _, removed := range names[:i] {
			if tagErr := s.cfg.Runtime.TagImage(ctx, name, removed); tagErr != nil {
				slog.Warn("scheduler: restore the other name of a kept image", "tag", removed, "error", tagErr)
			}
		}
		return false
	}
	return true
}

// imageRepo returns the repository of a tagged image reference, or "" for a
// reference with no tag or a digest.
func imageRepo(ref string) string {
	i := strings.LastIndex(ref, ":")
	if i < 0 || strings.ContainsAny(ref[i:], "/@") || strings.Contains(ref, "@") {
		return ""
	}
	return ref[:i]
}

// twinRepo returns the other name a session image repository is published
// under, cloudfield-standard and cloudfield-standard or cloudfield-browser and
// cloudfield-browser, or "" for any other repository.
func twinRepo(repo string) string {
	for _, kind := range []string{"standard", "browser"} {
		if dir, ok := strings.CutSuffix(repo, "/cloudfield-"+kind); ok {
			return dir + "/cloudfield-" + kind
		}
		if dir, ok := strings.CutSuffix(repo, "/cloudfield-"+kind); ok {
			return dir + "/cloudfield-" + kind
		}
	}
	return ""
}

// sessionImageRepos is repo and its twin; none for "".
func sessionImageRepos(repo string) []string {
	if repo == "" {
		return nil
	}
	if twin := twinRepo(repo); twin != "" {
		return []string{repo, twin}
	}
	return []string{repo}
}

// twinImage is ref under its repository's other name, or "" when it has none.
func twinImage(ref string) string {
	repo := imageRepo(ref)
	if twin := twinRepo(repo); twin != "" {
		return twin + ref[len(repo):]
	}
	return ""
}
