// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/content"
	"github.com/containerd/containerd/v2/core/images"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/errdefs"
	"github.com/containerd/platforms"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/identity"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	// destNamespace is the namespace containerd's CRI plugin keeps its images in.
	destNamespace = "k8s.io"
	// labelCopiedFrom names the namespace a k8s.io record was copied from.
	labelCopiedFrom = "io.rancherdesktop.copied-from"
	// labelCopiedTarget holds the target digest of the copier's last write to a
	// k8s.io record. owned compares it with the record's current target.
	labelCopiedTarget = "io.rancherdesktop.copied-target"
	// labelCopiedName holds the name of the copier's k8s.io record.
	// `ctr images tag --local` copies every label to the new name, so owned
	// compares this label with the record's name.
	labelCopiedName = "io.rancherdesktop.copied-name"
	// labelCRIImage marks a k8s.io record as managed by CRI. When CRI handles an
	// event for a record without this label, it claims the record and writes
	// back the target it read when it started on the event. If the copier
	// retargeted the record in between, that write undoes the retarget. The
	// copier sets the label on its copies, so CRI doesn't claim them. But CRI
	// pins some names, such as the sandbox image, and expects labelCRIPinned
	// on their records too. A copy of such a name lacks that label, so CRI
	// still claims it, and the race above stays open for it. Without a write
	// in between, CRI's claim adds only labelCRIPinned, and the copy stays the
	// copier's.
	labelCRIImage = "io.cri-containerd.image"
	// labelCRIPinned marks an image that CRI keeps, such as k3s's pause image.
	labelCRIPinned = "io.cri-containerd.pinned"
)

const (
	// retryDelay is how long the copier waits before its first retry of a
	// name it failed to reconcile.
	retryDelay = time.Second
	// maxRetryDelay is the longest delay between two retries of a name, the
	// same as the longest delay between CRI's own retries of a failed event.
	maxRetryDelay = 5 * time.Minute
)

// sourceNamespaces lists the namespaces to copy from, in lookup order. When
// both hold a name, docker's record (moby) wins over nerdctl's (default).
var sourceNamespaces = []string{"moby", "default"}

// errRecordChanged reports that another writer created, changed or deleted a
// k8s.io record after the copier read it.
var errRecordChanged = errors.New("the k8s.io record changed meanwhile")

// action is what reconciling a name does to its k8s.io record.
type action int

const (
	actionNone action = iota
	actionCopy
	actionDelete
	actionRepair
)

func (a action) String() string {
	switch a {
	case actionCopy:
		return "copy"
	case actionDelete:
		return "delete"
	case actionRepair:
		return "repair"
	default:
		return "none"
	}
}

// copyable reports whether name is a canonical image name with a registry. It
// rejects docker's moby-dangling@sha256: records and CRI's sha256: ID records.
func copyable(name string) bool {
	_, err := reference.ParseNamed(name)
	return err == nil
}

// isIDRecord reports whether name is one of CRI's image ID records, a bare
// sha256 digest. A name such as sha256:5000/team/app:v1 names a registry host
// and isn't one.
func isIDRecord(name string) bool {
	d, err := digest.Parse(name)
	return err == nil && d.Algorithm() == digest.SHA256
}

// owned reports whether the copier owns a k8s.io record. It does while the
// record's target still matches labelCopiedTarget and its name matches
// labelCopiedName. A CRI pull through the transfer service, CRI's default,
// replaces every label on the record, so a record that CRI pulled over a copy
// belongs to CRI.
func owned(img images.Image) bool {
	return img.Labels[labelCopiedTarget] == img.Target.Digest.String() &&
		img.Labels[labelCopiedName] == img.Name
}

// decide picks the action for one name, given its source record (nil when
// neither source namespace has the name) and its k8s.io record (nil when
// missing). It replaces a record it doesn't own only when docker or nerdctl
// wrote the source record after the last write to the k8s.io record, so a CRI
// pull stays until docker or nerdctl writes the source record again. It never
// writes or deletes a record that CRI pinned. When the copier owns the k8s.io
// record and the record already has the source's target, it picks
// actionRepair.
func decide(src, dst *images.Image) action {
	if src != nil && dst != nil && dst.Target.Digest == src.Target.Digest && owned(*dst) {
		// repairBlobs doesn't write the record, so it repairs a pinned copy too.
		return actionRepair
	}
	if dst != nil && dst.Labels[labelCRIPinned] == "pinned" {
		return actionNone
	}
	if src == nil {
		if dst != nil && owned(*dst) {
			return actionDelete
		}
		return actionNone
	}
	switch {
	case dst == nil:
		return actionCopy
	case dst.Target.Digest == src.Target.Digest:
		// Leave it alone, so an image CRI pulled itself stays CRI's.
		return actionNone
	case owned(*dst):
		return actionCopy
	case src.UpdatedAt.After(dst.UpdatedAt):
		// docker or nerdctl wrote the source record after the last write to
		// the k8s.io record, so the local image wins, even when that write left
		// the target unchanged. labelCopiedTarget can't tell this, because a
		// CRI pull drops it. Both timestamps come from the same containerd and
		// the guest clock, so the order comes out wrong when that clock steps
		// back between the two writes, even across a reboot. A client that
		// sends a SOURCE_DATE_EPOCH writes that time instead, so its tag loses
		// to an earlier CRI pull. ctr does when the variable is in its
		// environment, and buildkit's image exporter does for a build given
		// one.
		return actionCopy
	default:
		return actionNone
	}
}

// copier copies image records from the source namespaces into k8s.io and keeps
// track of deletions put off while a container uses the image, and of names
// to reconcile again after a failure.
type copier struct {
	client         *containerd.Client
	pendingNames   map[string]struct{}
	pendingDigests map[digest.Digest]struct{}
	retries        map[string]retry
	// now returns the current time; tests replace it to move the clock.
	now func() time.Time
}

// retry records how often reconciling a name failed in a row, and when the
// copier tries it again.
type retry struct {
	attempts int
	due      time.Time
}

func newCopier(client *containerd.Client) *copier {
	return &copier{
		client:         client,
		pendingNames:   map[string]struct{}{},
		pendingDigests: map[digest.Digest]struct{}{},
		retries:        map[string]retry{},
		now:            time.Now,
	}
}

// backoff returns the delay before the next retry of a name that failed to
// reconcile attempts times in a row. The delay is retryDelay after the first
// failure and doubles with each further failure, up to maxRetryDelay.
func backoff(attempts int) time.Duration {
	delay := retryDelay
	for i := 1; i < attempts && delay < maxRetryDelay; i++ {
		delay *= 2
	}
	return min(delay, maxRetryDelay)
}

// reconcileOrRetry reconciles name. When the reconcile fails while the copier
// runs, it logs the error and schedules a retry with a growing delay. When the
// reconcile succeeds, it drops any retry scheduled for name. Without the
// retry, a transient failure would leave the k8s.io record stale until the
// next event for the name, and a pod that started meanwhile could run the
// previous image. containerd can return an error after it has committed a
// write, such as when releasing the lease fails after a copy. The retry then
// finds the write done, so it doesn't delete the ID records of the old target.
// Those wait for the next startup sweep.
func (c *copier) reconcileOrRetry(ctx context.Context, name string) {
	err := c.reconcileName(ctx, name)
	if err == nil {
		delete(c.retries, name)
		return
	}
	if ctx.Err() != nil {
		// The copier is stopping, and a later start with Kubernetes on
		// reconciles every name.
		return
	}
	attempts := c.retries[name].attempts + 1
	delay := backoff(attempts)
	c.retries[name] = retry{attempts: attempts, due: c.now().Add(delay)}
	slog.ErrorContext(ctx, "failed to reconcile image", "name", name, "error", err, "retry_in", delay)
}

// retryDue reconciles every name whose retry is due. The retry reads the
// source and k8s.io records again, so it takes into account a CRI pull or a
// local retag made since the failure.
func (c *copier) retryDue(ctx context.Context) {
	now := c.now()
	for name, r := range c.retries {
		if !r.due.After(now) {
			c.reconcileOrRetry(ctx, name)
		}
	}
}

// nextRetry returns the earliest due time of the scheduled retries, and false
// when none is scheduled.
func (c *copier) nextRetry() (time.Time, bool) {
	var next time.Time
	for _, r := range c.retries {
		if next.IsZero() || r.due.Before(next) {
			next = r.due
		}
	}
	return next, !next.IsZero()
}

func destContext(ctx context.Context) context.Context {
	return namespaces.WithNamespace(ctx, destNamespace)
}

// getImage returns the named record in namespace ns, or nil when it is missing.
func (c *copier) getImage(ctx context.Context, ns, name string) (*images.Image, error) {
	img, err := c.client.ImageService().Get(namespaces.WithNamespace(ctx, ns), name)
	if errdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get %s in %s: %w", name, ns, err)
	}
	return &img, nil
}

// reconcileName brings the k8s.io record for name in line with the source
// namespaces.
func (c *copier) reconcileName(ctx context.Context, name string) error {
	err := c.reconcileNameOnce(ctx, name)
	if errors.Is(err, errRecordChanged) {
		// Decide again with the record as the other writer left it.
		err = c.reconcileNameOnce(ctx, name)
	}
	return err
}

// reconcileNameOnce reads the source and k8s.io records for name and acts on
// what decide picks.
func (c *copier) reconcileNameOnce(ctx context.Context, name string) error {
	src, srcNS, err := c.findSource(ctx, name)
	if err != nil {
		return err
	}
	dst, err := c.getImage(ctx, destNamespace, name)
	if err != nil {
		return err
	}
	switch decide(src, dst) {
	case actionCopy:
		return c.copyImage(ctx, srcNS, *src, dst)
	case actionDelete:
		return c.deleteName(ctx, *dst)
	case actionRepair:
		return c.repairBlobs(ctx, srcNS, *dst)
	default:
		return nil
	}
}

// findSource returns the first source record for name that the guest can run,
// and its namespace, or nil when neither source namespace has one.
func (c *copier) findSource(ctx context.Context, name string) (*images.Image, string, error) {
	for _, ns := range sourceNamespaces {
		img, err := c.getImage(ctx, ns, name)
		if err != nil {
			return nil, "", err
		}
		if img == nil {
			continue
		}
		ok, err := c.runnable(ctx, ns, *img)
		if err != nil {
			return nil, "", err
		}
		if ok {
			return img, ns, nil
		}
		slog.InfoContext(ctx, "skipping image that this platform can't run", "name", name, "namespace", ns)
	}
	return nil, "", nil
}

// copyImage adds the blobs of src to k8s.io and points the k8s.io record at
// src's target. dst is the existing k8s.io record, or nil.
func (c *copier) copyImage(ctx context.Context, srcNS string, src images.Image, dst *images.Image) error {
	if err := c.copyRecord(ctx, srcNS, src, dst); err != nil {
		return err
	}
	if dst == nil {
		slog.InfoContext(ctx, "copied image", "name", src.Name, "digest", src.Target.Digest, "from", srcNS)
		return nil
	}
	slog.InfoContext(ctx, "retargeted image", "name", src.Name, "digest", src.Target.Digest,
		"previous", dst.Target.Digest, "from", srcNS)
	c.deleteIDRecordsOrRetry(ctx, dst.Target.Digest)
	return nil
}

// copyRecord commits the blobs and writes the k8s.io record under a lease, so
// the garbage collector can't remove the blobs before the record refers to
// them.
func (c *copier) copyRecord(ctx context.Context, srcNS string, src images.Image, dst *images.Image) (retErr error) {
	leaseCtx, done, err := c.client.WithLease(destContext(ctx))
	if err != nil {
		return fmt.Errorf("create lease: %w", err)
	}
	defer func() {
		if err := done(context.WithoutCancel(leaseCtx)); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("release lease: %w", err))
		}
	}()
	if err := c.commitBlobs(leaseCtx, srcNS, src.Target); err != nil {
		return fmt.Errorf("commit blobs of %s: %w", src.Name, err)
	}
	return c.writeRecord(leaseCtx, srcNS, src, dst)
}

// repairBlobs looks for blobs of the copier's record dst that are missing
// from k8s.io, and registers in k8s.io those that are in the source
// namespace by now. It doesn't write the record.
//
// A pull can leave out a layer blob when containerd's unpacker reuses an
// existing snapshot. commitBlobs skips each blob missing from the source, so
// the copy then lacks that layer too. But CRI needs the layer to unpack the
// image, because k8s.io keeps snapshots of its own. When a later pull fetches
// the blob into the source namespace, the target stays the same, so decide
// doesn't copy the image again. A blob still missing from the source stays
// missing in k8s.io.
func (c *copier) repairBlobs(ctx context.Context, srcNS string, dst images.Image) (retErr error) {
	missing, err := c.missingBlobs(ctx, dst)
	if err != nil || missing == 0 {
		return err
	}
	leaseCtx, done, err := c.client.WithLease(destContext(ctx))
	if err != nil {
		return fmt.Errorf("create lease: %w", err)
	}
	defer func() {
		if err := done(context.WithoutCancel(leaseCtx)); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("release lease: %w", err))
		}
	}()
	if err := c.commitBlobs(leaseCtx, srcNS, dst.Target); err != nil {
		return fmt.Errorf("commit blobs of %s: %w", dst.Name, err)
	}
	still, err := c.missingBlobs(leaseCtx, dst)
	if err != nil {
		return err
	}
	if still < missing {
		slog.InfoContext(ctx, "registered missing image blobs", "name", dst.Name, "digest", dst.Target.Digest,
			"registered", missing-still, "missing", still, "from", srcNS)
	}
	if still > 0 {
		slog.InfoContext(ctx, "copied image lacks blobs that its source lacks too", "name", dst.Name,
			"digest", dst.Target.Digest, "missing", still, "from", srcNS)
	}
	return nil
}

// missingBlobs counts the config and layer blobs of dst for the guest's
// platform that are missing from k8s.io. When k8s.io can't find the
// manifest, it counts the target as the one missing blob.
func (c *copier) missingBlobs(ctx context.Context, dst images.Image) (int, error) {
	_, _, _, missing, err := images.Check(destContext(ctx), c.client.ContentStore(), dst.Target, platforms.Default())
	if err != nil {
		return 0, fmt.Errorf("check blobs of %s: %w", dst.Name, err)
	}
	return len(missing), nil
}

// commitBlobs records in k8s.io every blob reachable from target. Under
// containerd's default "shared" content policy, a writer committed without
// writing any data records a blob that another namespace already has, and
// doesn't copy it.
func (c *copier) commitBlobs(ctx context.Context, srcNS string, target ocispec.Descriptor) error {
	cs := c.client.ContentStore()
	srcCtx := namespaces.WithNamespace(ctx, srcNS)
	dstCtx := destContext(ctx)
	handler := images.HandlerFunc(func(_ context.Context, desc ocispec.Descriptor) ([]ocispec.Descriptor, error) {
		info, err := cs.Info(srcCtx, desc.Digest)
		if errdefs.IsNotFound(err) {
			// The source lacks the blobs of platforms it didn't pull; skip them.
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		w, err := cs.Writer(dstCtx, content.WithRef("rd-image-copier-"+desc.Digest.String()), content.WithDescriptor(desc))
		switch {
		case errdefs.IsAlreadyExists(err):
		case err != nil:
			return nil, err
		default:
			err := w.Commit(dstCtx, desc.Size, desc.Digest, content.WithLabels(info.Labels))
			closeErr := w.Close()
			if err != nil && !errdefs.IsAlreadyExists(err) {
				return nil, fmt.Errorf("commit %s: %w", desc.Digest, err)
			}
			if closeErr != nil {
				return nil, fmt.Errorf("close writer for %s: %w", desc.Digest, closeErr)
			}
		}
		return images.Children(srcCtx, cs, desc)
	})
	return images.Walk(srcCtx, handler, target)
}

// runnable reports whether the guest can run img from namespace ns. CRI fails
// to load an index without a manifest for the guest's platform. It retries the
// failed event with a backoff that grows to 5 minutes, and it holds every
// later event for the name until a retry succeeds.
func (c *copier) runnable(ctx context.Context, ns string, img images.Image) (bool, error) {
	nsCtx := namespaces.WithNamespace(ctx, ns)
	cs := c.client.ContentStore()
	configDesc, err := images.Config(nsCtx, cs, img.Target, platforms.Default())
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read config of %s in %s: %w", img.Name, ns, err)
	}
	if !images.IsManifestType(img.Target.MediaType) {
		// images.Config picked the manifest by the platform in its index
		// entry, as CRI does. When the entry names a platform, images.Config
		// doesn't read the config blob. But CRI reads it.
		_, err := cs.Info(nsCtx, configDesc.Digest)
		if errdefs.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read config of %s in %s: %w", img.Name, ns, err)
		}
		return true, nil
	}
	// images.Config checks the platform of a manifest only when it reaches the
	// manifest through an index. CRI loads a target manifest for another
	// platform, and the pod then fails to start, so check its config here. A
	// config that doesn't name an architecture passes, because CRI runs it.
	platform, err := images.ConfigPlatform(nsCtx, cs, configDesc)
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read platform of %s in %s: %w", img.Name, ns, err)
	}
	return platform.Architecture == "" || platforms.Default().Match(platform), nil
}

// writeRecord creates the k8s.io record when it is missing. Otherwise it
// updates only the target, the copier's labels and labelCRIImage, so CRI's
// other labels stay. It returns errRecordChanged when another writer created
// the record first, or changed or deleted it before unchanged checks it.
func (c *copier) writeRecord(ctx context.Context, srcNS string, src images.Image, dst *images.Image) error {
	is := c.client.ImageService()
	dstCtx := destContext(ctx)
	img := images.Image{
		Name:   src.Name,
		Target: src.Target,
		Labels: map[string]string{
			labelCopiedFrom:   srcNS,
			labelCopiedTarget: src.Target.Digest.String(),
			labelCopiedName:   src.Name,
			labelCRIImage:     "managed",
		},
	}
	if dst == nil {
		_, err := is.Create(dstCtx, img)
		if errdefs.IsAlreadyExists(err) {
			return fmt.Errorf("create %s: %w", src.Name, errRecordChanged)
		}
		if err != nil {
			return fmt.Errorf("create %s: %w", src.Name, err)
		}
		return nil
	}
	if err := c.unchanged(ctx, *dst); err != nil {
		return err
	}
	_, err := is.Update(dstCtx, img, "target", "labels."+labelCopiedFrom, "labels."+labelCopiedTarget,
		"labels."+labelCopiedName, "labels."+labelCRIImage)
	if err != nil {
		return fmt.Errorf("update %s: %w", src.Name, err)
	}
	return nil
}

// deleteName deletes the copier's k8s.io record dst and CRI's ID records for
// its target, or puts that off while a container uses the image.
func (c *copier) deleteName(ctx context.Context, dst images.Image) error {
	busy, err := c.inUse(ctx, dst.Target)
	if err != nil {
		return err
	}
	if busy {
		slog.InfoContext(ctx, "deferring deletion of image in use", "name", dst.Name, "digest", dst.Target.Digest)
		c.pendingNames[dst.Name] = struct{}{}
		return nil
	}
	if err := c.unchanged(ctx, dst); err != nil {
		return err
	}
	// containerd reports NotFound when the record is gone or no longer has
	// dst's target.
	err = c.client.ImageService().Delete(destContext(ctx), dst.Name, images.DeleteTarget(&dst.Target))
	switch {
	case errdefs.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("delete %s: %w", dst.Name, err)
	default:
		slog.InfoContext(ctx, "deleted image", "name", dst.Name, "digest", dst.Target.Digest)
	}
	c.deleteIDRecordsOrRetry(ctx, dst.Target.Digest)
	return nil
}

// unchanged returns errRecordChanged unless the k8s.io record dst still has the
// UpdatedAt of the copier's read. containerd's image Update can't check the
// record first, and its Delete checks only the target digest, so this narrows
// the window for another writer, such as a CRI pull, to the time between this
// read and the write.
func (c *copier) unchanged(ctx context.Context, dst images.Image) error {
	cur, err := c.getImage(ctx, destNamespace, dst.Name)
	if err != nil {
		return err
	}
	if cur == nil || !cur.UpdatedAt.Equal(dst.UpdatedAt) {
		return fmt.Errorf("%s: %w", dst.Name, errRecordChanged)
	}
	return nil
}

// deleteIDRecords deletes CRI's sha256: ID records with target digest d, unless
// a name record in k8s.io still has that target or CRI pinned the image. While
// a container uses the image, it puts the deletion off.
func (c *copier) deleteIDRecords(ctx context.Context, d digest.Digest) error {
	is := c.client.ImageService()
	dstCtx := destContext(ctx)
	all, err := is.List(dstCtx, fmt.Sprintf("target.digest==%q", d))
	if err != nil {
		return fmt.Errorf("list images in %s: %w", destNamespace, err)
	}
	var ids []images.Image
	for _, img := range all {
		if img.Target.Digest != d {
			continue
		}
		if !isIDRecord(img.Name) || img.Labels[labelCRIPinned] == "pinned" {
			return nil
		}
		ids = append(ids, img)
	}
	if len(ids) == 0 {
		return nil
	}
	busy, err := c.inUse(ctx, ids[0].Target)
	if err != nil {
		return err
	}
	if busy {
		slog.InfoContext(ctx, "deferring deletion of image ID records in use", "digest", d)
		c.pendingDigests[d] = struct{}{}
		return nil
	}
	// A CRI pull of another name with digest d while inUse ran still loses its
	// ID record here, pinned or not. The pull leaves the ID record's target as
	// it is, so DeleteTarget can't tell.
	for _, img := range ids {
		err := is.Delete(dstCtx, img.Name, images.DeleteTarget(&img.Target))
		switch {
		case errdefs.IsNotFound(err):
		case err != nil:
			return fmt.Errorf("delete %s: %w", img.Name, err)
		default:
			slog.InfoContext(ctx, "deleted image ID record", "name", img.Name, "digest", d)
		}
	}
	return nil
}

// deleteIDRecordsOrRetry calls deleteIDRecords. When that fails while the
// copier runs, it logs the error and keeps d pending, so retryPending tries
// again on the next container deletion. It doesn't return the error, because
// reconciling a name again doesn't retry the deletion of d's ID records.
func (c *copier) deleteIDRecordsOrRetry(ctx context.Context, d digest.Digest) {
	err := c.deleteIDRecords(ctx, d)
	if err == nil || ctx.Err() != nil {
		// When the copier is stopping, its next start deletes the ID records
		// in sweepOrphans.
		return
	}
	slog.ErrorContext(ctx, "failed to delete image ID records", "digest", d, "error", err)
	c.pendingDigests[d] = struct{}{}
}

// inUse reports whether a k8s.io container, running or stopped, uses an image
// whose uncompressed layers (diffIDs) match this target's, in order. Images
// that differ only in their config or in how their layers are compressed match
// too, and an image with no layers matches every container whose snapshot
// lacks a parent, so a deletion can wait longer than it needs to.
// CRI sets a container's Image field to one of the image's names, and that
// name can point at another image by now, so this looks for a container
// snapshot whose parent is the image's chain ID for the default platform.
func (c *copier) inUse(ctx context.Context, target ocispec.Descriptor) (bool, error) {
	dstCtx := destContext(ctx)
	img := containerd.NewImage(c.client, images.Image{Name: target.Digest.String(), Target: target})
	diffIDs, err := img.RootFS(dstCtx)
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read image config of %s: %w", target.Digest, err)
	}
	chainID := identity.ChainID(diffIDs).String()
	containers, err := c.client.ContainerService().List(dstCtx)
	if err != nil {
		return false, fmt.Errorf("list containers in %s: %w", destNamespace, err)
	}
	for _, ctr := range containers {
		if ctr.SnapshotKey == "" {
			continue
		}
		info, err := c.client.SnapshotService(ctr.Snapshotter).Stat(dstCtx, ctr.SnapshotKey)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("stat snapshot %s of container %s: %w", ctr.SnapshotKey, ctr.ID, err)
		}
		// When the snapshotter can't remap IDs and slow_chown is set, the
		// snapshot of a container with a user namespace ID mapping has a
		// remapped parent, so such a container doesn't count here. The guest's
		// containerd config doesn't set slow_chown.
		if info.Parent == chainID {
			return true, nil
		}
	}
	return false, nil
}

// retryPending retries the deletions put off while a container used the image,
// and the failed ID record deletions kept by deleteIDRecordsOrRetry. A name
// whose deletion is still put off becomes pending again through deleteName.
// reconcileOrRetry and deleteIDRecordsOrRetry handle a failure.
func (c *copier) retryPending(ctx context.Context) {
	names, digests := c.pendingNames, c.pendingDigests
	c.pendingNames = map[string]struct{}{}
	c.pendingDigests = map[digest.Digest]struct{}{}
	for name := range names {
		c.reconcileOrRetry(ctx, name)
	}
	for d := range digests {
		c.deleteIDRecordsOrRetry(ctx, d)
	}
}

// removeCopies deletes the copier's own k8s.io records, whether or not a
// container uses their image, and then each orphaned ID record unless a
// container uses its image. It runs while Kubernetes is off, when no pod can
// start. It tries every deletion of a copy and returns the errors of those
// that failed, so systemd runs the copier again. sweepOrphans only logs a
// failed ID record deletion, so an unreadable image doesn't restart the copier
// every 5 seconds.
func (c *copier) removeCopies(ctx context.Context) error {
	is := c.client.ImageService()
	dstCtx := destContext(ctx)
	imgs, err := is.List(dstCtx)
	if err != nil {
		return fmt.Errorf("list images in %s: %w", destNamespace, err)
	}
	var errs []error
	for _, img := range imgs {
		if !owned(img) || !copyable(img.Name) || img.Labels[labelCRIPinned] == "pinned" {
			continue
		}
		// unchanged fails when another writer changed the record since the
		// list. The copier then exits 1, and its next run decides again.
		if err := c.unchanged(ctx, img); err != nil {
			errs = append(errs, err)
			continue
		}
		err := is.Delete(dstCtx, img.Name, images.DeleteTarget(&img.Target))
		switch {
		case errdefs.IsNotFound(err):
		case err != nil:
			errs = append(errs, fmt.Errorf("delete %s: %w", img.Name, err))
		default:
			slog.InfoContext(ctx, "deleted image", "name", img.Name, "digest", img.Target.Digest)
		}
	}
	errs = append(errs, c.sweepOrphans(ctx))
	return errors.Join(errs...)
}

// reconcileAll reconciles every copyable name in the source namespaces and
// every k8s.io record that belongs to the copier, then deletes orphaned ID
// records. reconcileOrRetry handles a name that fails.
func (c *copier) reconcileAll(ctx context.Context) error {
	names := map[string]struct{}{}
	for _, ns := range sourceNamespaces {
		imgs, err := c.client.ImageService().List(namespaces.WithNamespace(ctx, ns))
		if err != nil {
			return fmt.Errorf("list images in %s: %w", ns, err)
		}
		for _, img := range imgs {
			if copyable(img.Name) {
				names[img.Name] = struct{}{}
			}
		}
	}
	dstImgs, err := c.client.ImageService().List(destContext(ctx))
	if err != nil {
		return fmt.Errorf("list images in %s: %w", destNamespace, err)
	}
	for _, img := range dstImgs {
		if owned(img) && copyable(img.Name) {
			names[img.Name] = struct{}{}
		}
	}
	for name := range names {
		c.reconcileOrRetry(ctx, name)
	}
	return c.sweepOrphans(ctx)
}

// sweepOrphans deletes each k8s.io ID record unless a name record has the same
// target. deleteIDRecords lists the records again before it deletes them,
// because another writer, such as a CRI pull of the same image, may have added
// a name for the target since the sweep listed them. That narrows the window
// for such a writer but doesn't close it.
func (c *copier) sweepOrphans(ctx context.Context) error {
	imgs, err := c.client.ImageService().List(destContext(ctx))
	if err != nil {
		return fmt.Errorf("list images in %s: %w", destNamespace, err)
	}
	named := map[digest.Digest]bool{}
	for _, img := range imgs {
		if !isIDRecord(img.Name) {
			named[img.Target.Digest] = true
		}
	}
	orphans := map[digest.Digest]struct{}{}
	for _, img := range imgs {
		if isIDRecord(img.Name) && !named[img.Target.Digest] {
			orphans[img.Target.Digest] = struct{}{}
		}
	}
	for d := range orphans {
		err := c.deleteIDRecords(ctx, d)
		if ctx.Err() != nil {
			// The copier is stopping, and its next start sweeps again.
			return nil
		}
		if err != nil {
			slog.ErrorContext(ctx, "failed to delete image ID records", "digest", d, "error", err)
		}
	}
	return nil
}
