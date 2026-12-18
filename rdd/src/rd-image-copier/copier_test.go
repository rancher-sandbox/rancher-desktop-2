// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/containers"
	"github.com/containerd/containerd/v2/core/content"
	"github.com/containerd/containerd/v2/core/images"
	"github.com/containerd/containerd/v2/core/leases"
	"github.com/containerd/containerd/v2/core/metadata"
	"github.com/containerd/containerd/v2/core/mount"
	"github.com/containerd/containerd/v2/core/snapshots"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/containerd/v2/plugins/content/local"
	"github.com/containerd/containerd/v2/plugins/snapshots/native"
	"github.com/containerd/errdefs"
	"github.com/containerd/log"
	"github.com/containerd/platforms"
	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	bolt "go.etcd.io/bbolt"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestCopyable(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"docker.io/library/nginx:latest", true},
		{"registry.example.com:5000/team/app:v1", true},
		{"docker.io/library/nginx@sha256:" + digest.FromString("a").Encoded(), true},
		{"moby-dangling@sha256:" + digest.FromString("a").Encoded(), false},
		{"sha256:" + digest.FromString("a").Encoded(), false},
		{"nginx:latest", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := copyable(tt.name); got != tt.want {
			t.Errorf("copyable(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestIsIDRecord(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"sha256:" + digest.FromString("a").Encoded(), true},
		{"sha256:5000/team/app:v1", false},
		{"docker.io/library/app:v1", false},
	}
	for _, tt := range tests {
		if got := isIDRecord(tt.name); got != tt.want {
			t.Errorf("isIDRecord(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestDecide(t *testing.T) {
	const name = "docker.io/library/nginx:latest"
	// The source record was last written at srcUpdated; a k8s.io record was
	// last written before it or after it.
	srcUpdated := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	before, after := srcUpdated.Add(-time.Minute), srcUpdated.Add(time.Minute)
	record := func(target string, copiedTarget string, updated time.Time) *images.Image {
		img := &images.Image{
			Name:      name,
			Target:    ocispec.Descriptor{Digest: digest.FromString(target)},
			UpdatedAt: updated,
			Labels:    map[string]string{},
		}
		if copiedTarget != "" {
			img.Labels[labelCopiedTarget] = digest.FromString(copiedTarget).String()
			img.Labels[labelCopiedName] = name
		}
		return img
	}
	pinned := func(img *images.Image) *images.Image {
		img.Labels[labelCRIPinned] = "pinned"
		return img
	}
	// `ctr images tag --local` copies a copy's labels to another name.
	alias := func(img *images.Image) *images.Image {
		img.Labels[labelCopiedName] = "docker.io/library/other:latest"
		return img
	}
	src := record("new", "", srcUpdated)
	tests := []struct {
		desc string
		src  *images.Image
		dst  *images.Image
		want action
	}{
		{"missing everywhere", nil, nil, actionNone},
		{"new image", src, nil, actionCopy},
		{"same target, CRI's record", src, record("new", "", after), actionNone},
		{"same target, copier's record", src, record("new", "new", after), actionRepair},
		{"same target, pinned copy", src, pinned(record("new", "new", after)), actionRepair},
		{"same target, CRI's pinned record", src, pinned(record("new", "", after)), actionNone},
		{"same target, alias of another copy", src, alias(record("new", "new", after)), actionNone},
		{"other target, copier's record", src, record("old", "old", before), actionCopy},
		// A CRI pull replaces the copier's labels.
		{"source written after CRI's pull", src, record("pulled", "", before), actionCopy},
		{"CRI pulled after source write", src, record("pulled", "", after), actionNone},
		{"pinned copy, other target", src, pinned(record("old", "old", before)), actionNone},
		{"pinned copy, source gone", nil, pinned(record("old", "old", before)), actionNone},
		{"source gone, copier's record", nil, record("old", "old", before), actionDelete},
		{"source gone, CRI's record", nil, record("old", "", after), actionNone},
		{"alias of another copy, other target", src, alias(record("old", "old", after)), actionNone},
		{"source gone, alias of another copy", nil, alias(record("old", "old", before)), actionNone},
	}
	for _, tt := range tests {
		if got := decide(tt.src, tt.dst); got != tt.want {
			t.Errorf("%s: decide() = %v, want %v", tt.desc, got, tt.want)
		}
	}
}

// newTestClient returns a containerd client backed by a metadata store in a
// temporary directory, and that store's image store. When wrap is given, the
// client uses the image store that wrap returns.
func newTestClient(t *testing.T, wrap ...func(images.Store) images.Store) (*containerd.Client, images.Store) {
	t.Helper()
	return newFaultClient(t, nil, wrap...)
}

// testSnapshotter names the snapshotter of the test client.
const testSnapshotter = "native"

// newFaultClient is newTestClient, but when f isn't nil, each call through
// the client to its content, image, container, lease and snapshot stores goes
// through f. f doesn't see snapshotter Close, the calls on a content reader,
// or the calls on a content writer other than Commit and Close.
func newFaultClient(t *testing.T, f *faults, wrap ...func(images.Store) images.Store) (*containerd.Client, images.Store) {
	t.Helper()
	// The local content store logs a warning on hosts other than Linux.
	assert.NilError(t, log.SetLevel("error"))
	dir := t.TempDir()
	// Skipping fsync keeps the fault sweep, which builds a store per run, fast.
	db, err := bolt.Open(filepath.Join(dir, "meta.db"), 0o600, &bolt.Options{NoSync: true})
	assert.NilError(t, err)
	t.Cleanup(func() { db.Close() })
	cs, err := local.NewStore(filepath.Join(dir, "content"))
	assert.NilError(t, err)
	sn, err := native.NewSnapshotter(filepath.Join(dir, "snapshots"))
	assert.NilError(t, err)
	m := metadata.NewDB(db, cs, map[string]snapshots.Snapshotter{testSnapshotter: sn})
	assert.NilError(t, m.Init(t.Context()))
	store := metadata.NewImageStore(m)
	clientStore := images.Store(store)
	for _, w := range wrap {
		clientStore = w(clientStore)
	}
	var (
		clientContent    = m.ContentStore()
		clientContainers = metadata.NewContainerStore(m)
		clientLeases     = metadata.NewLeaseManager(m)
		clientSnapshots  = m.Snapshotter(testSnapshotter)
	)
	if f != nil {
		clientStore = faultImages{clientStore, f}
		clientContent = faultContent{clientContent, f}
		clientContainers = faultContainers{clientContainers, f}
		clientLeases = faultLeases{clientLeases, f}
		clientSnapshots = faultSnapshots{clientSnapshots, f}
	}
	client, err := containerd.New("", containerd.WithServices(
		containerd.WithImageStore(clientStore),
		containerd.WithContentStore(clientContent),
		containerd.WithContainerStore(clientContainers),
		containerd.WithLeasesService(clientLeases),
		containerd.WithSnapshotters(map[string]snapshots.Snapshotter{testSnapshotter: clientSnapshots}),
	))
	assert.NilError(t, err)
	return client, store
}

func TestRemoveCopies(t *testing.T) {
	ctx := t.Context()
	client, store := newTestClient(t)

	target := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: digest.FromString("image"), Size: 5}
	copied := func(name string) map[string]string {
		return map[string]string{labelCopiedTarget: target.Digest.String(), labelCopiedName: name}
	}
	pinned := copied("docker.io/library/pinned:v1")
	pinned[labelCRIPinned] = "pinned"
	records := []struct {
		name   string
		labels map[string]string
		keep   bool
	}{
		{"docker.io/library/copy:v1", copied("docker.io/library/copy:v1"), false},
		// `ctr images tag --local` copies the labels of copy:v1.
		{"docker.io/library/alias:v1", copied("docker.io/library/copy:v1"), true},
		{"docker.io/library/pinned:v1", pinned, true},
		{"docker.io/library/pulled:v1", map[string]string{labelCRIImage: "managed"}, true},
	}
	k8s := destContext(ctx)
	for _, r := range records {
		_, err := store.Create(k8s, images.Image{Name: r.name, Target: target, Labels: r.labels})
		assert.NilError(t, err)
	}
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	assert.NilError(t, newCopier(client).removeCopies(ctx))
	assert.Assert(t, is.Contains(logs.String(), `msg="deleted image" name=docker.io/library/copy:v1`))
	for _, r := range records {
		_, err := store.Get(k8s, r.name)
		assert.Check(t, is.Equal(err == nil, r.keep), "%s: get error %v", r.name, err)
	}
}

// TestStaleRecord checks that the copier leaves a k8s.io record alone when
// another writer created, changed or deleted it after the copier read it.
func TestStaleRecord(t *testing.T) {
	const name = "docker.io/library/app:v1"
	manifest := func(s string) ocispec.Descriptor {
		return ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: digest.FromString(s), Size: 5}
	}
	src := images.Image{Name: name, Target: manifest("docker")}
	copied, pulled := manifest("copied"), manifest("pulled")
	create := func(c *copier, _ *images.Image) error { return c.writeRecord(t.Context(), "moby", src, nil) }
	update := func(c *copier, read *images.Image) error { return c.writeRecord(t.Context(), "moby", src, read) }
	remove := func(c *copier, read *images.Image) error { return c.deleteName(t.Context(), *read) }
	// A CRI pull through the transfer service, CRI's default, replaces the
	// whole record, labels included.
	pullCreate := func(target ocispec.Descriptor) func(context.Context, images.Store) error {
		return func(k8s context.Context, store images.Store) error {
			_, err := store.Create(k8s, images.Image{Name: name, Target: target})
			return err
		}
	}
	pull := func(target ocispec.Descriptor) func(context.Context, images.Store) error {
		return func(k8s context.Context, store images.Store) error {
			_, err := store.Update(k8s, images.Image{Name: name, Target: target})
			return err
		}
	}
	// CRI's local pull pins an existing record by updating only its target and
	// pinned label, so the copier's labels stay.
	pin := func(k8s context.Context, store images.Store) error {
		_, err := store.Update(k8s, images.Image{Name: name, Target: copied, Labels: map[string]string{
			labelCRIPinned: "pinned",
		}}, "labels."+labelCRIPinned)
		return err
	}
	deletion := func(k8s context.Context, store images.Store) error { return store.Delete(k8s, name) }
	tests := []struct {
		desc string
		// readCopy says whether the copier read its own copy before the
		// other writer acted; otherwise it read no record.
		readCopy bool
		call     func(c *copier, read *images.Image) error
		write    func(k8s context.Context, store images.Store) error
	}{
		{"create after a CRI pull created the record", false, create, pullCreate(pulled)},
		{"update after a CRI pull of another digest", true, update, pull(pulled)},
		{"update after a CRI pull of the same digest", true, update, pull(copied)},
		{"update after CRI pinned the copy", true, update, pin},
		{"update after a deletion", true, update, deletion},
		{"delete after a CRI pull of another digest", true, remove, pull(pulled)},
		{"delete after a CRI pull of the same digest", true, remove, pull(copied)},
		{"delete after CRI pinned the copy", true, remove, pin},
		{"delete after a deletion", true, remove, deletion},
	}
	for _, tt := range tests {
		t.Run(tt.desc, func(t *testing.T) {
			ctx := t.Context()
			client, store := newTestClient(t)
			k8s := destContext(ctx)
			var read *images.Image
			if tt.readCopy {
				img, err := store.Create(k8s, images.Image{Name: name, Target: copied, Labels: map[string]string{
					labelCopiedTarget: copied.Digest.String(),
					labelCopiedName:   name,
				}})
				assert.NilError(t, err)
				read = &img
				// Windows' clock advances once per tick, so two writes in a
				// row can get the same UpdatedAt, and then unchanged can't
				// tell them apart.
				for !time.Now().After(img.UpdatedAt) {
					time.Sleep(time.Millisecond)
				}
			}
			assert.NilError(t, tt.write(k8s, store))
			want, err := store.Get(k8s, name)
			deleted := errdefs.IsNotFound(err)
			if !deleted {
				assert.NilError(t, err)
				if read != nil {
					assert.Assert(t, want.UpdatedAt.After(read.UpdatedAt))
				}
			}

			assert.Check(t, is.ErrorIs(tt.call(newCopier(client), read), errRecordChanged))
			got, err := store.Get(k8s, name)
			if deleted {
				assert.Check(t, errdefs.IsNotFound(err), "the copier recreated the record: %v", err)
				return
			}
			assert.NilError(t, err)
			assert.Check(t, is.DeepEqual(got, want), "the copier changed the other writer's record")
		})
	}
}

// writeBlob writes data into the content store of the namespace in ctx and
// returns its descriptor.
func writeBlob(ctx context.Context, t *testing.T, cs content.Store, mediaType string, data []byte) ocispec.Descriptor {
	t.Helper()
	desc := ocispec.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
	assert.NilError(t, content.WriteBlob(ctx, cs, desc.Digest.String(), bytes.NewReader(data), desc))
	return desc
}

// writeImage writes a single-manifest image with one layer for architecture
// arch into the content store of namespace ns, and returns its manifest
// descriptor.
func writeImage(t *testing.T, client *containerd.Client, ns, arch string) ocispec.Descriptor {
	t.Helper()
	ctx := namespaces.WithNamespace(t.Context(), ns)
	cs := client.ContentStore()
	layerDesc := writeBlob(ctx, t, cs, ocispec.MediaTypeImageLayer, []byte("layer of "+arch))
	config, err := json.Marshal(ocispec.Image{
		Platform: ocispec.Platform{OS: platforms.DefaultSpec().OS, Architecture: arch},
		RootFS:   ocispec.RootFS{Type: "layers", DiffIDs: []digest.Digest{layerDesc.Digest}},
	})
	assert.NilError(t, err)
	manifest, err := json.Marshal(ocispec.Manifest{
		MediaType: ocispec.MediaTypeImageManifest,
		Config:    writeBlob(ctx, t, cs, ocispec.MediaTypeImageConfig, config),
		Layers:    []ocispec.Descriptor{layerDesc},
	})
	assert.NilError(t, err)
	return writeBlob(ctx, t, cs, ocispec.MediaTypeImageManifest, manifest)
}

func TestRunnableManifest(t *testing.T) {
	other := "s390x"
	if runtime.GOARCH == other {
		other = "amd64"
	}
	tests := []struct {
		arch string
		want bool
	}{
		{platforms.DefaultSpec().Architecture, true},
		{other, false},
		// CRI runs an image whose config doesn't name an architecture.
		{"", true},
	}
	for _, tt := range tests {
		client, _ := newTestClient(t)
		target := writeImage(t, client, "moby", tt.arch)
		img := images.Image{Name: "docker.io/library/app:v1", Target: target}
		got, err := newCopier(client).runnable(t.Context(), "moby", img)
		assert.NilError(t, err)
		assert.Check(t, is.Equal(got, tt.want), "architecture %q", tt.arch)
	}
}

// TestRunnableIndex checks that runnable picks the guest's manifest in an
// index by the platform in its index entry, as CRI does, even when the
// manifest's config names another architecture. It also checks that an index
// whose config blob is missing doesn't count as runnable.
func TestRunnableIndex(t *testing.T) {
	other := "s390x"
	if runtime.GOARCH == other {
		other = "amd64"
	}
	for _, configArch := range []string{platforms.DefaultSpec().Architecture, other} {
		client, _ := newTestClient(t)
		ctx := namespaces.WithNamespace(t.Context(), "moby")
		cs := client.ContentStore()
		manifest := writeImage(t, client, "moby", configArch)
		platform := platforms.DefaultSpec()
		manifest.Platform = &platform
		index, err := json.Marshal(ocispec.Index{
			Versioned: specs.Versioned{SchemaVersion: 2},
			MediaType: ocispec.MediaTypeImageIndex,
			Manifests: []ocispec.Descriptor{manifest},
		})
		assert.NilError(t, err)
		target := writeBlob(ctx, t, cs, ocispec.MediaTypeImageIndex, index)
		img := images.Image{Name: "docker.io/library/app:v1", Target: target}
		c := newCopier(client)
		got, err := c.runnable(t.Context(), "moby", img)
		assert.NilError(t, err)
		assert.Check(t, got, "config architecture %q: an index with its config isn't runnable", configArch)

		config, err := images.Config(ctx, cs, manifest, platforms.Default())
		assert.NilError(t, err)
		assert.NilError(t, cs.Delete(ctx, config.Digest))
		got, err = c.runnable(t.Context(), "moby", img)
		assert.NilError(t, err)
		assert.Check(t, !got, "config architecture %q: an index without its config is runnable", configArch)
	}
}

func TestDeleteIDRecordsPinned(t *testing.T) {
	d := digest.FromString("image")
	target := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: d, Size: 5}
	tests := []struct {
		labels map[string]string
		keep   bool
	}{
		{map[string]string{labelCRIPinned: "pinned"}, true},
		{nil, false},
	}
	for _, tt := range tests {
		ctx := t.Context()
		client, store := newTestClient(t)
		k8s := destContext(ctx)
		_, err := store.Create(k8s, images.Image{Name: d.String(), Target: target, Labels: tt.labels})
		assert.NilError(t, err)
		assert.NilError(t, newCopier(client).deleteIDRecords(ctx, d))
		_, err = store.Get(k8s, d.String())
		assert.Check(t, is.Equal(err == nil, tt.keep), "labels %v: get error %v", tt.labels, err)
	}
}

// hookStore calls its after function once, when the first Get or List that
// match accepts returns, so another writer can act between the copier's read
// and its write.
type hookStore struct {
	images.Store
	match func(op, name string) bool
	after func()
	fired bool
}

func (s *hookStore) run(op, name string) {
	if !s.fired && s.match(op, name) {
		s.fired = true
		s.after()
	}
}

func (s *hookStore) Get(ctx context.Context, name string) (images.Image, error) {
	img, err := s.Store.Get(ctx, name)
	s.run("get", name)
	return img, err
}

func (s *hookStore) List(ctx context.Context, filters ...string) ([]images.Image, error) {
	imgs, err := s.Store.List(ctx, filters...)
	s.run("list", "")
	return imgs, err
}

// TestConcurrentWriter checks that the copier leaves a k8s.io record alone
// when a CRI pull retargets it between the copier's read and its deletion.
func TestConcurrentWriter(t *testing.T) {
	const name = "docker.io/library/app:v1"
	manifest := func(s string) ocispec.Descriptor {
		return ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: digest.FromString(s), Size: 5}
	}
	copied, pulled := manifest("copied"), manifest("pulled")
	tests := []struct {
		desc string
		// The CRI pull runs right after the store call that op names.
		op   string
		call func(ctx context.Context, c *copier, read images.Image) error
		want error
	}{
		// removeCopies lists the records, then reads the copy again.
		{"removeCopies after its list", "list", func(ctx context.Context, c *copier, _ images.Image) error {
			return c.removeCopies(ctx)
		}, errRecordChanged},
		// The pull comes after unchanged read the record, so only the
		// target check of the deletion catches it. containerd reports
		// NotFound, which deleteName treats as a record already gone.
		{"deleteName after its reread", "get", func(ctx context.Context, c *copier, read images.Image) error {
			return c.deleteName(ctx, read)
		}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.desc, func(t *testing.T) {
			ctx := t.Context()
			k8s := destContext(ctx)
			var hook *hookStore
			client, store := newTestClient(t, func(s images.Store) images.Store {
				hook = &hookStore{Store: s, match: func(op, n string) bool {
					return op == tt.op && (op == "list" || n == name)
				}}
				return hook
			})
			read, err := store.Create(k8s, images.Image{Name: name, Target: copied, Labels: map[string]string{
				labelCopiedTarget: copied.Digest.String(),
				labelCopiedName:   name,
			}})
			assert.NilError(t, err)
			// Windows' clock advances once per tick; the pull must change
			// UpdatedAt.
			for !time.Now().After(read.UpdatedAt) {
				time.Sleep(time.Millisecond)
			}
			hook.after = func() {
				_, err := store.Update(k8s, images.Image{Name: name, Target: pulled})
				assert.Check(t, err)
			}

			err = tt.call(ctx, newCopier(client), read)
			assert.Assert(t, hook.fired)
			if tt.want == nil {
				assert.Check(t, err)
			} else {
				assert.Check(t, is.ErrorIs(err, tt.want))
			}
			got, err := store.Get(k8s, name)
			assert.NilError(t, err, "the copier deleted the pulled record")
			assert.Check(t, is.Equal(got.Target.Digest, pulled.Digest))
		})
	}
}

// TestRepairBlobs copies an image whose layer is missing from the source
// namespace, then adds the layer to the source. It checks that the copier
// registers the layer in k8s.io without writing the k8s.io record again.
func TestRepairBlobs(t *testing.T) {
	const name = "docker.io/library/app:v1"
	ctx := t.Context()
	client, store := newTestClient(t)
	cs := client.ContentStore()
	src, k8s := namespaces.WithNamespace(ctx, "default"), destContext(ctx)
	arch := platforms.DefaultSpec().Architecture
	manifest := writeImage(t, client, "default", arch)
	manifest.Platform = &ocispec.Platform{OS: platforms.DefaultSpec().OS, Architecture: arch}
	idx, err := json.Marshal(ocispec.Index{
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: []ocispec.Descriptor{manifest},
	})
	assert.NilError(t, err)
	target := writeBlob(src, t, cs, ocispec.MediaTypeImageIndex, idx)
	layer := digest.FromBytes([]byte("layer of " + arch))
	assert.NilError(t, cs.Delete(src, layer))
	srcImg, err := store.Create(src, images.Image{Name: name, Target: target})
	assert.NilError(t, err)
	missing := func() int {
		t.Helper()
		_, _, _, missing, err := images.Check(k8s, cs, target, platforms.Default())
		assert.NilError(t, err)
		return len(missing)
	}
	c := newCopier(client)
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

	assert.NilError(t, c.reconcileName(ctx, name))
	assert.Check(t, is.Equal(missing(), 1), "after copying from a source without the layer")
	copied, err := store.Get(k8s, name)
	assert.NilError(t, err)
	assert.NilError(t, c.reconcileName(ctx, name))
	assert.Check(t, !strings.Contains(logs.String(), "registered missing image blobs"),
		"logged a repair while the source still lacked the layer")
	assert.Check(t, is.Contains(logs.String(), "copied image lacks blobs that its source lacks too"))

	writeImage(t, client, "default", arch)
	_, err = store.Update(src, srcImg)
	assert.NilError(t, err)
	assert.NilError(t, c.reconcileName(ctx, name))
	assert.Check(t, is.Equal(missing(), 0), "after the source got its layer")
	got, err := store.Get(k8s, name)
	assert.NilError(t, err)
	assert.Check(t, is.DeepEqual(got, copied), "the repair wrote the k8s.io record")
	assert.Check(t, is.Contains(logs.String(), `msg="registered missing image blobs" name=docker.io/library/app:v1`))

	assert.NilError(t, cs.Delete(k8s, layer))
	assert.NilError(t, c.reconcileAll(ctx))
	assert.Check(t, is.Equal(missing(), 0), "after deleting the layer from k8s.io and running reconcileAll")
}

func TestBackoff(t *testing.T) {
	tests := []struct {
		attempts int
		want     time.Duration
	}{
		{1, time.Second},
		{2, 2 * time.Second},
		{3, 4 * time.Second},
		{20, 5 * time.Minute},
		{math.MaxInt, 5 * time.Minute},
	}
	for _, tt := range tests {
		assert.Check(t, is.Equal(backoff(tt.attempts), tt.want), "attempts %d", tt.attempts)
	}
}

// failStore fails each Get of name in k8s.io while failures is positive, and
// each Delete of name in k8s.io while deleteFailures is positive.
type failStore struct {
	images.Store
	name           string
	failures       int
	deleteFailures int
}

func (s *failStore) Get(ctx context.Context, name string) (images.Image, error) {
	if ns, _ := namespaces.Namespace(ctx); ns == destNamespace && name == s.name && s.failures > 0 {
		s.failures--
		return images.Image{}, errors.New("injected failure")
	}
	return s.Store.Get(ctx, name)
}

func (s *failStore) Delete(ctx context.Context, name string, opts ...images.DeleteOpt) error {
	if ns, _ := namespaces.Namespace(ctx); ns == destNamespace && name == s.name && s.deleteFailures > 0 {
		s.deleteFailures--
		return errors.New("injected failure")
	}
	return s.Store.Delete(ctx, name, opts...)
}

// TestRetryQueue checks that a failed reconcile schedules a retry with a
// doubling delay, and that a retry copies the record once the store stops
// failing.
func TestRetryQueue(t *testing.T) {
	const name = "docker.io/library/app:v1"
	ctx := t.Context()
	fail := &failStore{name: name, failures: 2}
	client, store := newTestClient(t, func(s images.Store) images.Store {
		fail.Store = s
		return fail
	})
	target := writeImage(t, client, "default", platforms.DefaultSpec().Architecture)
	_, err := store.Create(namespaces.WithNamespace(ctx, "default"), images.Image{Name: name, Target: target})
	assert.NilError(t, err)
	c := newCopier(client)
	now := time.Unix(1000, 0)
	c.now = func() time.Time { return now }
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	k8s := destContext(ctx)

	c.reconcileOrRetry(ctx, name)
	next, ok := c.nextRetry()
	assert.Check(t, ok, "no retry after the first failure")
	assert.Check(t, is.Equal(next, now.Add(time.Second)))
	assert.Check(t, is.Contains(logs.String(), `msg="failed to reconcile image" name=docker.io/library/app:v1`))

	now = now.Add(time.Second - time.Millisecond)
	c.retryDue(ctx)
	assert.Check(t, is.Equal(fail.failures, 1), "retried before the retry was due")
	_, err = store.Get(k8s, name)
	assert.Check(t, errdefs.IsNotFound(err), "the record exists before the retry: %v", err)

	now = now.Add(time.Millisecond)
	c.retryDue(ctx)
	next, ok = c.nextRetry()
	assert.Check(t, ok, "no retry after the second failure")
	assert.Check(t, is.Equal(next, now.Add(2*time.Second)))

	now = now.Add(2 * time.Second)
	c.retryDue(ctx)
	got, err := store.Get(k8s, name)
	assert.NilError(t, err, "the retry did not copy the record")
	assert.Check(t, is.Equal(got.Target.Digest, target.Digest))
	_, ok = c.nextRetry()
	assert.Check(t, !ok, "a retry is still scheduled after success")
}

// TestRetryRouting checks that the startup pass and the retry of a deferred
// deletion schedule a retry for a name they failed to reconcile.
func TestRetryRouting(t *testing.T) {
	const name = "docker.io/library/app:v1"
	ctx := t.Context()
	fail := &failStore{name: name}
	client, store := newTestClient(t, func(s images.Store) images.Store {
		fail.Store = s
		return fail
	})
	target := writeImage(t, client, "default", platforms.DefaultSpec().Architecture)
	_, err := store.Create(namespaces.WithNamespace(ctx, "default"), images.Image{Name: name, Target: target})
	assert.NilError(t, err)
	c := newCopier(client)
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

	fail.failures = 1
	assert.NilError(t, c.reconcileAll(ctx))
	_, ok := c.nextRetry()
	assert.Check(t, ok, "reconcileAll didn't schedule a retry")

	c.retries = map[string]retry{}
	c.pendingNames[name] = struct{}{}
	fail.failures = 1
	c.retryPending(ctx)
	_, ok = c.nextRetry()
	assert.Check(t, ok, "retryPending didn't schedule a retry")
}

// TestRemoveCopiesFailure checks that removeCopies goes on after a failed
// deletion and returns its error, so that systemd runs the copier again.
func TestRemoveCopiesFailure(t *testing.T) {
	const failing, other = "docker.io/library/a:v1", "docker.io/library/b:v1"
	ctx := t.Context()
	fail := &failStore{name: failing, deleteFailures: 1}
	client, store := newTestClient(t, func(s images.Store) images.Store {
		fail.Store = s
		return fail
	})
	target := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: digest.FromString("image"), Size: 5}
	k8s := destContext(ctx)
	for _, name := range []string{failing, other} {
		labels := map[string]string{labelCopiedTarget: target.Digest.String(), labelCopiedName: name}
		_, err := store.Create(k8s, images.Image{Name: name, Target: target, Labels: labels})
		assert.NilError(t, err)
	}
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	c := newCopier(client)

	assert.Check(t, is.ErrorContains(c.removeCopies(ctx), "injected failure"))
	_, err := store.Get(k8s, other)
	assert.Check(t, errdefs.IsNotFound(err), "%s survived another copy's failed deletion: %v", other, err)
	assert.NilError(t, c.removeCopies(ctx))
	_, err = store.Get(k8s, failing)
	assert.Check(t, errdefs.IsNotFound(err), "%s survived the second pass: %v", failing, err)
}

// TestIDRecordRetry checks that an ID record whose deletion failed stays
// pending, even after a failed retry, until a retry deletes it.
func TestIDRecordRetry(t *testing.T) {
	d := digest.FromString("image")
	ctx := t.Context()
	fail := &failStore{name: d.String(), deleteFailures: 2}
	client, store := newTestClient(t, func(s images.Store) images.Store {
		fail.Store = s
		return fail
	})
	target := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: d, Size: 5}
	k8s := destContext(ctx)
	_, err := store.Create(k8s, images.Image{Name: d.String(), Target: target})
	assert.NilError(t, err)
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	c := newCopier(client)

	c.deleteIDRecordsOrRetry(ctx, d)
	assert.Check(t, is.Contains(logs.String(), "injected failure"))
	assert.Check(t, is.Contains(c.pendingDigests, d))
	c.retryPending(ctx)
	_, err = store.Get(k8s, d.String())
	assert.Check(t, err, "the ID record is gone, though its deletion failed")
	c.retryPending(ctx)
	_, err = store.Get(k8s, d.String())
	assert.Check(t, errdefs.IsNotFound(err), "the ID record survived the retries: %v", err)
	assert.Check(t, is.Len(c.pendingDigests, 0))
}

// TestRetargetIDRecordFailure checks what happens when the copier retargets
// a name and then fails to delete the previous target's ID record. The digest
// stays pending, and the name doesn't get a retry, because the copier has
// written its record.
func TestRetargetIDRecordFailure(t *testing.T) {
	const name = "docker.io/library/app:v1"
	old := digest.FromString("old")
	ctx := t.Context()
	fail := &failStore{name: old.String(), deleteFailures: 1}
	client, store := newTestClient(t, func(s images.Store) images.Store {
		fail.Store = s
		return fail
	})
	target := writeImage(t, client, "default", platforms.DefaultSpec().Architecture)
	_, err := store.Create(namespaces.WithNamespace(ctx, "default"), images.Image{Name: name, Target: target})
	assert.NilError(t, err)
	oldTarget := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: old, Size: 5}
	k8s := destContext(ctx)
	labels := map[string]string{labelCopiedTarget: old.String(), labelCopiedName: name}
	_, err = store.Create(k8s, images.Image{Name: name, Target: oldTarget, Labels: labels})
	assert.NilError(t, err)
	_, err = store.Create(k8s, images.Image{Name: old.String(), Target: oldTarget})
	assert.NilError(t, err)
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	c := newCopier(client)

	c.reconcileOrRetry(ctx, name)
	img, err := store.Get(k8s, name)
	assert.NilError(t, err)
	assert.Check(t, is.Equal(img.Target.Digest, target.Digest))
	assert.Check(t, is.Contains(logs.String(), "injected failure"))
	assert.Check(t, is.Contains(c.pendingDigests, old))
	_, ok := c.nextRetry()
	assert.Check(t, !ok, "the name got a retry, though its record was written")
}

// TestStopping checks that reconcileOrRetry, deleteIDRecordsOrRetry and
// sweepOrphans neither log a failure nor keep it for a retry once the copier's
// context is cancelled, since the copier is stopping.
func TestStopping(t *testing.T) {
	const name = "docker.io/library/app:v1"
	d := digest.FromString("image")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

	client, _ := newTestClient(t, func(s images.Store) images.Store {
		return &failStore{Store: s, name: name, failures: 1}
	})
	c := newCopier(client)
	c.reconcileOrRetry(ctx, name)
	_, ok := c.nextRetry()
	assert.Check(t, !ok, "reconcileOrRetry scheduled a retry")

	fail := &failStore{name: d.String(), deleteFailures: 2}
	client, store := newTestClient(t, func(s images.Store) images.Store {
		fail.Store = s
		return fail
	})
	target := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageManifest, Digest: d, Size: 5}
	_, err := store.Create(destContext(t.Context()), images.Image{Name: d.String(), Target: target})
	assert.NilError(t, err)
	c = newCopier(client)
	c.deleteIDRecordsOrRetry(ctx, d)
	assert.Check(t, is.Len(c.pendingDigests, 0))
	assert.NilError(t, c.sweepOrphans(ctx))
	assert.Check(t, is.Equal(fail.deleteFailures, 0), "deleteIDRecordsOrRetry or sweepOrphans didn't try its deletion")

	assert.Check(t, is.Equal(logs.String(), ""))
}

// errInjected is the error that faults injects. The copier accepts NotFound
// and AlreadyExists from some calls, but errInjected is neither, so the copier
// must treat it as a failure.
var errInjected = errors.New("injected failure")

// faults counts the calls through the test client's stores while armed, and
// fails the call numbered fail, counting from 1. failed names that call.
type faults struct {
	armed  bool
	fail   int
	calls  int
	failed string
}

// hit counts a call of method and returns errInjected when it is the one to
// fail.
func (f *faults) hit(ctx context.Context, method string) error {
	if !f.armed {
		return nil
	}
	f.calls++
	if f.calls != f.fail {
		return nil
	}
	ns, _ := namespaces.Namespace(ctx)
	f.failed = method + " in " + ns
	return errInjected
}

// faultCall calls fn unless f fails this call of method.
func faultCall[T any](ctx context.Context, f *faults, method string, fn func() (T, error)) (T, error) {
	if err := f.hit(ctx, method); err != nil {
		var zero T
		return zero, err
	}
	return fn()
}

// faultCheck calls fn unless f fails this call of method.
func faultCheck(ctx context.Context, f *faults, method string, fn func() error) error {
	if err := f.hit(ctx, method); err != nil {
		return err
	}
	return fn()
}

type faultImages struct {
	images.Store
	f *faults
}

func (s faultImages) Get(ctx context.Context, name string) (images.Image, error) {
	return faultCall(ctx, s.f, "images.Get", func() (images.Image, error) { return s.Store.Get(ctx, name) })
}

func (s faultImages) List(ctx context.Context, filters ...string) ([]images.Image, error) {
	return faultCall(ctx, s.f, "images.List", func() ([]images.Image, error) { return s.Store.List(ctx, filters...) })
}

func (s faultImages) Create(ctx context.Context, img images.Image) (images.Image, error) {
	return faultCall(ctx, s.f, "images.Create", func() (images.Image, error) { return s.Store.Create(ctx, img) })
}

func (s faultImages) Update(ctx context.Context, img images.Image, fieldpaths ...string) (images.Image, error) {
	return faultCall(ctx, s.f, "images.Update", func() (images.Image, error) {
		return s.Store.Update(ctx, img, fieldpaths...)
	})
}

func (s faultImages) Delete(ctx context.Context, name string, opts ...images.DeleteOpt) error {
	return faultCheck(ctx, s.f, "images.Delete", func() error { return s.Store.Delete(ctx, name, opts...) })
}

type faultContent struct {
	content.Store
	f *faults
}

func (s faultContent) Info(ctx context.Context, d digest.Digest) (content.Info, error) {
	return faultCall(ctx, s.f, "content.Info", func() (content.Info, error) { return s.Store.Info(ctx, d) })
}

func (s faultContent) Update(ctx context.Context, info content.Info, fieldpaths ...string) (content.Info, error) {
	return faultCall(ctx, s.f, "content.Update", func() (content.Info, error) {
		return s.Store.Update(ctx, info, fieldpaths...)
	})
}

func (s faultContent) Walk(ctx context.Context, fn content.WalkFunc, filters ...string) error {
	return faultCheck(ctx, s.f, "content.Walk", func() error { return s.Store.Walk(ctx, fn, filters...) })
}

func (s faultContent) Delete(ctx context.Context, d digest.Digest) error {
	return faultCheck(ctx, s.f, "content.Delete", func() error { return s.Store.Delete(ctx, d) })
}

func (s faultContent) ReaderAt(ctx context.Context, desc ocispec.Descriptor) (content.ReaderAt, error) {
	return faultCall(ctx, s.f, "content.ReaderAt", func() (content.ReaderAt, error) { return s.Store.ReaderAt(ctx, desc) })
}

func (s faultContent) Status(ctx context.Context, ref string) (content.Status, error) {
	return faultCall(ctx, s.f, "content.Status", func() (content.Status, error) { return s.Store.Status(ctx, ref) })
}

func (s faultContent) ListStatuses(ctx context.Context, filters ...string) ([]content.Status, error) {
	return faultCall(ctx, s.f, "content.ListStatuses", func() ([]content.Status, error) {
		return s.Store.ListStatuses(ctx, filters...)
	})
}

func (s faultContent) Abort(ctx context.Context, ref string) error {
	return faultCheck(ctx, s.f, "content.Abort", func() error { return s.Store.Abort(ctx, ref) })
}

func (s faultContent) Writer(ctx context.Context, opts ...content.WriterOpt) (content.Writer, error) {
	return faultCall(ctx, s.f, "content.Writer", func() (content.Writer, error) {
		w, err := s.Store.Writer(ctx, opts...)
		if err != nil {
			return nil, err
		}
		return faultWriter{w, s.f, ctx}, nil
	})
}

// faultWriter counts the Commit and Close of a content writer. Close has no
// context, so it reports the namespace of the Writer call.
type faultWriter struct {
	content.Writer
	f   *faults
	ctx context.Context
}

func (w faultWriter) Commit(ctx context.Context, size int64, expected digest.Digest, opts ...content.Opt) error {
	return faultCheck(ctx, w.f, "content.Writer.Commit", func() error { return w.Writer.Commit(ctx, size, expected, opts...) })
}

func (w faultWriter) Close() error {
	return faultCheck(w.ctx, w.f, "content.Writer.Close", w.Writer.Close)
}

type faultContainers struct {
	containers.Store
	f *faults
}

func (s faultContainers) Get(ctx context.Context, id string) (containers.Container, error) {
	return faultCall(ctx, s.f, "containers.Get", func() (containers.Container, error) { return s.Store.Get(ctx, id) })
}

func (s faultContainers) List(ctx context.Context, filters ...string) ([]containers.Container, error) {
	return faultCall(ctx, s.f, "containers.List", func() ([]containers.Container, error) {
		return s.Store.List(ctx, filters...)
	})
}

func (s faultContainers) Create(ctx context.Context, ctr containers.Container) (containers.Container, error) {
	return faultCall(ctx, s.f, "containers.Create", func() (containers.Container, error) {
		return s.Store.Create(ctx, ctr)
	})
}

func (s faultContainers) Update(ctx context.Context, ctr containers.Container, fieldpaths ...string) (containers.Container, error) {
	return faultCall(ctx, s.f, "containers.Update", func() (containers.Container, error) {
		return s.Store.Update(ctx, ctr, fieldpaths...)
	})
}

func (s faultContainers) Delete(ctx context.Context, id string) error {
	return faultCheck(ctx, s.f, "containers.Delete", func() error { return s.Store.Delete(ctx, id) })
}

type faultLeases struct {
	leases.Manager
	f *faults
}

func (s faultLeases) Create(ctx context.Context, opts ...leases.Opt) (leases.Lease, error) {
	return faultCall(ctx, s.f, "leases.Create", func() (leases.Lease, error) { return s.Manager.Create(ctx, opts...) })
}

func (s faultLeases) Delete(ctx context.Context, l leases.Lease, opts ...leases.DeleteOpt) error {
	return faultCheck(ctx, s.f, "leases.Delete", func() error { return s.Manager.Delete(ctx, l, opts...) })
}

func (s faultLeases) List(ctx context.Context, filters ...string) ([]leases.Lease, error) {
	return faultCall(ctx, s.f, "leases.List", func() ([]leases.Lease, error) { return s.Manager.List(ctx, filters...) })
}

func (s faultLeases) AddResource(ctx context.Context, l leases.Lease, r leases.Resource) error {
	return faultCheck(ctx, s.f, "leases.AddResource", func() error { return s.Manager.AddResource(ctx, l, r) })
}

func (s faultLeases) DeleteResource(ctx context.Context, l leases.Lease, r leases.Resource) error {
	return faultCheck(ctx, s.f, "leases.DeleteResource", func() error { return s.Manager.DeleteResource(ctx, l, r) })
}

func (s faultLeases) ListResources(ctx context.Context, l leases.Lease) ([]leases.Resource, error) {
	return faultCall(ctx, s.f, "leases.ListResources", func() ([]leases.Resource, error) {
		return s.Manager.ListResources(ctx, l)
	})
}

type faultSnapshots struct {
	snapshots.Snapshotter
	f *faults
}

func (s faultSnapshots) Stat(ctx context.Context, key string) (snapshots.Info, error) {
	return faultCall(ctx, s.f, "snapshots.Stat", func() (snapshots.Info, error) { return s.Snapshotter.Stat(ctx, key) })
}

func (s faultSnapshots) Update(ctx context.Context, info snapshots.Info, fieldpaths ...string) (snapshots.Info, error) {
	return faultCall(ctx, s.f, "snapshots.Update", func() (snapshots.Info, error) {
		return s.Snapshotter.Update(ctx, info, fieldpaths...)
	})
}

func (s faultSnapshots) Usage(ctx context.Context, key string) (snapshots.Usage, error) {
	return faultCall(ctx, s.f, "snapshots.Usage", func() (snapshots.Usage, error) { return s.Snapshotter.Usage(ctx, key) })
}

func (s faultSnapshots) Mounts(ctx context.Context, key string) ([]mount.Mount, error) {
	return faultCall(ctx, s.f, "snapshots.Mounts", func() ([]mount.Mount, error) { return s.Snapshotter.Mounts(ctx, key) })
}

func (s faultSnapshots) Prepare(ctx context.Context, key, parent string, opts ...snapshots.Opt) ([]mount.Mount, error) {
	return faultCall(ctx, s.f, "snapshots.Prepare", func() ([]mount.Mount, error) {
		return s.Snapshotter.Prepare(ctx, key, parent, opts...)
	})
}

func (s faultSnapshots) View(ctx context.Context, key, parent string, opts ...snapshots.Opt) ([]mount.Mount, error) {
	return faultCall(ctx, s.f, "snapshots.View", func() ([]mount.Mount, error) {
		return s.Snapshotter.View(ctx, key, parent, opts...)
	})
}

func (s faultSnapshots) Commit(ctx context.Context, name, key string, opts ...snapshots.Opt) error {
	return faultCheck(ctx, s.f, "snapshots.Commit", func() error { return s.Snapshotter.Commit(ctx, name, key, opts...) })
}

func (s faultSnapshots) Remove(ctx context.Context, key string) error {
	return faultCheck(ctx, s.f, "snapshots.Remove", func() error { return s.Snapshotter.Remove(ctx, key) })
}

func (s faultSnapshots) Walk(ctx context.Context, fn snapshots.WalkFunc, filters ...string) error {
	return faultCheck(ctx, s.f, "snapshots.Walk", func() error { return s.Snapshotter.Walk(ctx, fn, filters...) })
}

// k8sRecord holds the fields of a k8s.io record for the fault sweep to
// compare: its name and target, the copier's labels and labelCRIImage, and how
// many of its blobs are missing from k8s.io.
type k8sRecord struct {
	Name    string
	Target  digest.Digest
	Labels  map[string]string
	Missing int
}

// k8sRecords returns the k8s.io records, sorted by name.
func k8sRecords(t *testing.T, client *containerd.Client) []k8sRecord {
	t.Helper()
	k8s := destContext(t.Context())
	imgs, err := client.ImageService().List(k8s)
	assert.NilError(t, err)
	var recs []k8sRecord
	for _, img := range imgs {
		_, _, _, missing, err := images.Check(k8s, client.ContentStore(), img.Target, platforms.Default())
		assert.NilError(t, err)
		labels := map[string]string{}
		for _, l := range []string{labelCopiedFrom, labelCopiedTarget, labelCopiedName, labelCRIImage} {
			if v, ok := img.Labels[l]; ok {
				labels[l] = v
			}
		}
		recs = append(recs, k8sRecord{img.Name, img.Target.Digest, labels, len(missing)})
	}
	slices.SortFunc(recs, func(a, b k8sRecord) int { return strings.Compare(a.Name, b.Name) })
	return recs
}

// testSpec is an empty container spec. The container store rejects a
// container without a spec.
type testSpec struct{}

//nolint:revive,staticcheck // typeurl.Any declares the method with this name.
func (testSpec) GetTypeUrl() string { return "types.example.com/spec" }
func (testSpec) GetValue() []byte   { return nil }

// sweepScenario sets up the state before the pass under test.
type sweepScenario struct {
	desc string
	// setup builds the state and returns the names of the k8s.io records a
	// reconcile or startup pass must keep, because their source exists or a
	// container uses their image.
	setup func(t *testing.T, client *containerd.Client, store images.Store) (keep []string)
	// finish deletes the container that uses an image. In production, the
	// deletion sends a containers/delete event, and the copier runs
	// retryPending on that event.
	finish func(t *testing.T, client *containerd.Client)
	// defersName says whether the copier puts off deleting the name, because
	// a container uses the image of the name's k8s.io record.
	defersName bool
	// want names the k8s.io records after a reconcile or startup pass without
	// faults and, when finish is set, after finish and the retry it triggers.
	want []string
}

// sweepPass names the pass of the copier that TestFaultSweep runs with
// faults.
type sweepPass int

const (
	// passReconcile reconciles one name, as on an image event.
	passReconcile sweepPass = iota
	// passStartup reconciles every name and sweeps orphaned ID records, as
	// the copier does when it starts with Kubernetes.
	passStartup
	// passKubernetesOff removes the copies and sweeps orphaned ID records, as
	// the copier does when it starts without Kubernetes.
	passKubernetesOff
)

func (p sweepPass) String() string {
	return [...]string{"reconcile", "startup", "kubernetes off"}[p]
}

// TestFaultSweep runs each pass of the copier in each scenario, and in each
// run it fails one of the pass's calls through the client's stores. The first
// run fails the first call, the second run fails the second call, and so on,
// until the pass makes fewer calls than the number to fail. After each
// failure, it checks that the copier didn't delete a record it must keep, that
// it returned or logged the failure, and that it kept the failed work for a
// retry, unless the k8s.io records already equal those of a run without
// faults. It then runs the retries that production would run, and checks that
// they end in the k8s.io records of a run without faults.
func TestFaultSweep(t *testing.T) {
	const name = "docker.io/library/app:v1"
	arch := platforms.DefaultSpec().Architecture
	layer := digest.FromBytes([]byte("layer of " + arch))
	ctrID := "ctr"
	// copyThenDropSource copies a manifest image from default, adds its ID
	// record, and deletes its source record.
	copyThenDropSource := func(t *testing.T, client *containerd.Client, store images.Store) {
		src := namespaces.WithNamespace(t.Context(), "default")
		target := writeImage(t, client, "default", arch)
		_, err := store.Create(src, images.Image{Name: name, Target: target})
		assert.NilError(t, err)
		assert.NilError(t, newCopier(client).reconcileName(t.Context(), name))
		_, err = store.Create(destContext(t.Context()), images.Image{Name: target.Digest.String(), Target: target})
		assert.NilError(t, err)
		assert.NilError(t, store.Delete(src, name))
	}
	// useImage creates a k8s.io container whose snapshot has the parent
	// chainID, so inUse reports every image with that chain ID as in use.
	useImage := func(t *testing.T, client *containerd.Client, chainID digest.Digest) {
		k8s := destContext(t.Context())
		sn := client.SnapshotService(testSnapshotter)
		_, err := sn.Prepare(k8s, "base", "")
		assert.NilError(t, err)
		assert.NilError(t, sn.Commit(k8s, chainID.String(), "base"))
		_, err = sn.Prepare(k8s, ctrID, chainID.String())
		assert.NilError(t, err)
		_, err = client.ContainerService().Create(k8s, containers.Container{
			ID:          ctrID,
			Runtime:     containers.RuntimeInfo{Name: "io.containerd.runc.v2"},
			Spec:        testSpec{},
			Snapshotter: testSnapshotter,
			SnapshotKey: ctrID,
		})
		assert.NilError(t, err)
	}
	removeContainer := func(t *testing.T, client *containerd.Client) {
		assert.NilError(t, client.ContainerService().Delete(destContext(t.Context()), ctrID))
	}
	// retarget writes a new image as the source of name in moby. In k8s.io it
	// adds the copier's record of name with the target old, and an ID record
	// for old. It returns the ID record's name.
	retarget := func(t *testing.T, client *containerd.Client, store images.Store, old ocispec.Descriptor) string {
		target := writeImage(t, client, "moby", arch)
		_, err := store.Create(namespaces.WithNamespace(t.Context(), "moby"), images.Image{Name: name, Target: target})
		assert.NilError(t, err)
		k8s := destContext(t.Context())
		labels := map[string]string{labelCopiedTarget: old.Digest.String(), labelCopiedName: name}
		_, err = store.Create(k8s, images.Image{Name: name, Target: old, Labels: labels})
		assert.NilError(t, err)
		_, err = store.Create(k8s, images.Image{Name: old.Digest.String(), Target: old})
		assert.NilError(t, err)
		return old.Digest.String()
	}
	scenarios := []sweepScenario{
		{
			// An index target makes runnable read the config of the index's
			// manifest.
			desc: "first copy",
			setup: func(t *testing.T, client *containerd.Client, store images.Store) []string {
				src := namespaces.WithNamespace(t.Context(), "default")
				manifest := writeImage(t, client, "default", arch)
				platform := platforms.DefaultSpec()
				manifest.Platform = &platform
				idx, err := json.Marshal(ocispec.Index{
					Versioned: specs.Versioned{SchemaVersion: 2},
					MediaType: ocispec.MediaTypeImageIndex,
					Manifests: []ocispec.Descriptor{manifest},
				})
				assert.NilError(t, err)
				target := writeBlob(src, t, client.ContentStore(), ocispec.MediaTypeImageIndex, idx)
				_, err = store.Create(src, images.Image{Name: name, Target: target})
				assert.NilError(t, err)
				return nil
			},
			want: []string{name},
		},
		{
			desc: "retarget",
			setup: func(t *testing.T, client *containerd.Client, store images.Store) []string {
				retarget(t, client, store, ocispec.Descriptor{
					MediaType: ocispec.MediaTypeImageManifest, Digest: digest.FromString("old"), Size: 5,
				})
				return []string{name}
			},
			want: []string{name},
		},
		{
			// The old image's blobs are in k8s.io, so the copier can tell
			// that the container uses it.
			desc: "retarget while the old image is in use",
			setup: func(t *testing.T, client *containerd.Client, store images.Store) []string {
				// writeImage with no architecture writes another image.
				old := writeImage(t, client, destNamespace, "")
				id := retarget(t, client, store, old)
				useImage(t, client, digest.FromBytes([]byte("layer of ")))
				return []string{name, id}
			},
			finish: removeContainer,
			want:   []string{name},
		},
		{
			desc: "repair",
			setup: func(t *testing.T, client *containerd.Client, store images.Store) []string {
				src := namespaces.WithNamespace(t.Context(), "default")
				target := writeImage(t, client, "default", arch)
				assert.NilError(t, client.ContentStore().Delete(src, layer))
				_, err := store.Create(src, images.Image{Name: name, Target: target})
				assert.NilError(t, err)
				assert.NilError(t, newCopier(client).reconcileName(t.Context(), name))
				// The copy lacks the layer, and the source has it again.
				writeImage(t, client, "default", arch)
				return []string{name}
			},
			want: []string{name},
		},
		{
			desc: "delete",
			setup: func(t *testing.T, client *containerd.Client, store images.Store) []string {
				copyThenDropSource(t, client, store)
				return nil
			},
		},
		{
			desc: "delete while in use",
			setup: func(t *testing.T, client *containerd.Client, store images.Store) []string {
				copyThenDropSource(t, client, store)
				// writeImage gives the image one layer and uses the layer's
				// digest as its diffID, so that digest is the chain ID.
				useImage(t, client, layer)
				img, err := client.ImageService().Get(destContext(t.Context()), name)
				assert.NilError(t, err)
				return []string{name, img.Target.Digest.String()}
			},
			finish:     removeContainer,
			defersName: true,
		},
	}
	passes := map[sweepPass]func(c *copier, ctx context.Context) error{
		passReconcile: func(c *copier, ctx context.Context) error {
			c.reconcileOrRetry(ctx, name)
			return nil
		},
		passStartup:       (*copier).reconcileAll,
		passKubernetesOff: (*copier).removeCopies,
	}
	for _, sc := range scenarios {
		for _, pass := range []sweepPass{passReconcile, passStartup, passKubernetesOff} {
			t.Run(sc.desc+"/"+pass.String(), func(t *testing.T) {
				call := passes[pass]
				var want []k8sRecord
				// run sets up the scenario and runs the pass, failing the call
				// numbered fail, or no call when fail is 0. It checks the state
				// that the pass left, and returns the k8s.io records after the
				// retries.
				run := func(fail int) (calls int, failed string, got []k8sRecord) {
					ctx := t.Context()
					f := &faults{}
					client, store := newFaultClient(t, f)
					keep := sc.setup(t, client, store)
					if pass == passKubernetesOff {
						// removeCopies deletes a copy even while a container
						// uses its image, so the pass must keep only the
						// records that a run without faults keeps.
						keep = nil
						for _, r := range want {
							keep = append(keep, r.Name)
						}
					}
					c := newCopier(client)
					var logs bytes.Buffer
					defer slog.SetDefault(slog.Default())
					slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))

					f.armed, f.fail = true, fail
					err := call(c, ctx)
					f.armed = false
					where := "without faults"
					if f.failed != "" {
						where = fmt.Sprintf("failing call %d, %s", fail, f.failed)
					}
					for _, n := range keep {
						_, err := store.Get(destContext(ctx), n)
						assert.Check(t, err, "%s: deleted %s", where, n)
					}
					if f.failed == "" {
						assert.Check(t, err)
					}
					returned := errors.Is(err, errInjected)
					// deleteIDRecordsOrRetry and sweepOrphans both log this.
					// deleteIDRecordsOrRetry also keeps the digest pending, and
					// sweepOrphans doesn't. A digest put off for a container
					// stays pending too, so with one in use, a failed sweep
					// counts as idFailed. Each scenario has one such digest, so
					// it is the one the sweep failed on, and the container's
					// deletion retries it.
					idFailed := strings.Contains(logs.String(), "failed to delete image ID records")
					sweepFailed := idFailed && len(c.pendingDigests) == 0
					if f.failed != "" {
						logged := strings.Contains(logs.String(), errInjected.Error())
						assert.Check(t, returned || logged, "%s: neither returned nor logged the failure", where)
						_, retry := c.retries[name]
						var kept bool
						switch pass {
						case passKubernetesOff:
							// removeCopies returns the error when it fails to
							// list, check or delete a copy, so systemd runs the
							// copier again.
							kept = returned || sweepFailed && logged
						default:
							// main.go exits when the startup pass returns an
							// error, so systemd runs the copier again.
							kept = returned || retry ||
								idFailed && len(c.pendingDigests) > 0 ||
								pass == passStartup && sweepFailed ||
								sc.defersName && len(c.pendingNames) > 0
						}
						assert.Check(t, kept || is.DeepEqual(k8sRecords(t, client), want)().Success(),
							"%s: didn't keep the work for a retry, and the k8s.io records differ from a run without faults", where)
					}

					// The retries that production runs after the pass.
					if returned || sweepFailed && pass != passReconcile {
						// systemd runs the copier again, or the failed sweep
						// waits for the copier's next start.
						c = newCopier(client)
						assert.NilError(t, call(c, ctx))
					}
					if pass == passKubernetesOff {
						return f.calls, f.failed, k8sRecords(t, client)
					}
					if _, ok := c.retries[name]; ok {
						c.reconcileOrRetry(ctx, name)
					}
					switch {
					case sc.finish != nil:
						sc.finish(t, client)
						c.retryPending(ctx)
					case len(c.pendingDigests) > 0:
						// In production, only a container deletion makes the
						// copier retry a pending digest, so this stands in for
						// the next deletion.
						c.retryPending(ctx)
					}
					if pass == passReconcile && strings.HasPrefix(f.failed, "leases.Delete ") {
						// A lease release that fails after the record write
						// leaves the old target's ID records to the next
						// startup sweep. See reconcileOrRetry.
						assert.NilError(t, c.sweepOrphans(ctx))
					}
					return f.calls, f.failed, k8sRecords(t, client)
				}

				_, _, want = run(0)
				if pass != passKubernetesOff {
					var names []string
					for _, r := range want {
						names = append(names, r.Name)
						if copyable(r.Name) {
							assert.Check(t, is.Equal(r.Missing, 0), "%s lacks blobs after a run without faults", r.Name)
						}
					}
					assert.Check(t, is.DeepEqual(names, sc.want), "k8s.io records after a run without faults")
				}
				for fail := 1; ; fail++ {
					calls, failed, got := run(fail)
					if calls < fail {
						break
					}
					assert.Check(t, is.DeepEqual(got, want), "failing call %d, %s: the k8s.io records after the retries differ from a run without faults", fail, failed)
				}
			})
		}
	}
}
