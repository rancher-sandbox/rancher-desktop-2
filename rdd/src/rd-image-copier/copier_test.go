// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/content"
	"github.com/containerd/containerd/v2/core/images"
	"github.com/containerd/containerd/v2/core/metadata"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/containerd/v2/plugins/content/local"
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
	// The local content store logs a warning on hosts other than Linux.
	assert.NilError(t, log.SetLevel("error"))
	dir := t.TempDir()
	db, err := bolt.Open(filepath.Join(dir, "meta.db"), 0o600, nil)
	assert.NilError(t, err)
	t.Cleanup(func() { db.Close() })
	cs, err := local.NewStore(filepath.Join(dir, "content"))
	assert.NilError(t, err)
	m := metadata.NewDB(db, cs, nil)
	assert.NilError(t, m.Init(t.Context()))
	store := metadata.NewImageStore(m)
	clientStore := images.Store(store)
	for _, w := range wrap {
		clientStore = w(clientStore)
	}
	client, err := containerd.New("", containerd.WithServices(
		containerd.WithImageStore(clientStore),
		containerd.WithContentStore(m.ContentStore()),
		containerd.WithContainerStore(metadata.NewContainerStore(m)),
		containerd.WithLeasesService(metadata.NewLeaseManager(m)),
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
