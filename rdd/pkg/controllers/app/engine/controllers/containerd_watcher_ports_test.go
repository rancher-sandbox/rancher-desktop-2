// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"context"
	"sync"
	"testing"
	"time"

	apievents "github.com/containerd/containerd/api/events"
	tasks "github.com/containerd/containerd/api/services/tasks/v1"
	containerdclient "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/containers"
	"github.com/containerd/containerd/v2/core/events"
	"github.com/containerd/containerd/v2/core/images"
	"github.com/containerd/errdefs"
	typeurl "github.com/containerd/typeurl/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gotest.tools/v3/assert"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	containersv1alpha1 "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/containers/v1alpha1"
	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/util/api"
)

// portsStore answers container lookups for one nerdctl container until the
// container is deleted.
type portsStore struct {
	containers.Store
	mu   sync.Mutex
	gone bool
}

func (s *portsStore) Get(_ context.Context, id string) (containers.Container, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone {
		return containers.Container{}, errdefs.ErrNotFound
	}
	return containers.Container{
		ID: id, Image: "busybox", CreatedAt: time.Now(),
		Labels: map[string]string{"nerdctl/state-dir": "/var/lib/nerdctl/x/containers/default/" + id},
	}, nil
}

// portsTasks reports no task; pause holds the n-th task lookup.
type portsTasks struct {
	tasks.TasksClient
	mu    sync.Mutex
	calls int
	pause func(n int)
}

func (p *portsTasks) Get(context.Context, *tasks.GetRequest, ...grpc.CallOption) (*tasks.GetResponse, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	p.pause(n)
	return nil, status.Error(codes.NotFound, "no task")
}

type portsImages struct{ images.Store }

func (portsImages) Get(context.Context, string) (images.Image, error) {
	return images.Image{}, errdefs.ErrNotFound
}

// TestContainerdPortResyncOrder runs the watcher's real event loop and holds
// one task lookup to force each interleaving of a port resync with an event
// apply or a delete. The resync must not undo the ports or outlive the delete.
func TestContainerdPortResyncOrder(t *testing.T) {
	const ns, id = "default", "c1"
	mirrorName := api.MirrorName[*containersv1alpha1.Container](id, ns)
	key := client.ObjectKey{Namespace: "rdd", Name: mirrorName}
	envelope := func(ev any) *events.Envelope {
		a, err := typeurl.MarshalAny(ev)
		assert.NilError(t, err)
		return &events.Envelope{Namespace: ns, Event: a, Timestamp: time.Now()}
	}

	for _, tc := range []struct {
		name  string
		pause int // which task lookup to hold
	}{
		{"an event apply that read no ports finishes after the resync", 1},
		{"a delete is handled while the resync applies", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			assert.NilError(t, containersv1alpha1.AddToScheme(scheme))
			k8s := fake.NewClientBuilder().WithScheme(scheme).
				WithStatusSubresource(&containersv1alpha1.Container{}).Build()
			store := &portsStore{}
			held, release := make(chan struct{}), make(chan struct{})
			readGate := make(chan struct{})
			taskSvc := &portsTasks{pause: func(n int) {
				if n == tc.pause {
					close(held)
					<-release
				}
			}}
			cli, err := containerdclient.New("", containerdclient.WithServices(
				containerdclient.WithContainerStore(store),
				containerdclient.WithTaskClient(taskSvc),
				containerdclient.WithImageStore(portsImages{})))
			assert.NilError(t, err)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := &containerdWatcher{
				mirrorClient: mirrorClient{k8s: k8s, apiNamespace: "rdd"},
				cli:          cli,
				cancel:       cancel,
				done:         make(chan struct{}),
				starts:       map[string]metav1.Time{},
				ctx:          ctx,
				enqueue:      func() {},
			}
			w.initPorts()
			w.readGuestFile = func(context.Context, string) ([]byte, error) {
				<-readGate
				return []byte(`{"portMappings":[{"HostPort":8080,"ContainerPort":80,"Protocol":"tcp","HostIP":"0.0.0.0"}]}`), nil
			}
			eventCh, errCh := make(chan *events.Envelope), make(chan error)
			go w.run(ctx, eventCh, errCh)

			waitFor := func(cond func(err error, c *containersv1alpha1.Container) bool) {
				for range 30 {
					var c containersv1alpha1.Container
					if cond(k8s.Get(t.Context(), key, &c), &c) {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}

			eventCh <- envelope(&apievents.ContainerUpdate{ID: id})
			deleted := make(chan struct{})
			if tc.pause == 1 {
				// The event apply holds no ports. Let the read finish, give
				// the resync time to apply, then release the event apply.
				<-held
				close(readGate)
				waitFor(func(err error, c *containersv1alpha1.Container) bool {
					return err == nil && len(c.Status.Ports) == 1
				})
				close(deleted)
			} else {
				// The resync is held after the container lookup. Delete the
				// container and give the event loop time to remove the mirror.
				waitFor(func(err error, _ *containersv1alpha1.Container) bool { return err == nil })
				close(readGate)
				<-held
				store.mu.Lock()
				store.gone = true
				store.mu.Unlock()
				go func() {
					eventCh <- envelope(&apievents.ContainerDelete{ID: id})
					close(deleted)
				}()
				waitFor(func(err error, _ *containersv1alpha1.Container) bool {
					return apierrors.IsNotFound(err)
				})
			}
			close(release)
			<-deleted
			time.Sleep(300 * time.Millisecond)

			var c containersv1alpha1.Container
			err = k8s.Get(t.Context(), key, &c)
			if tc.pause == 1 {
				assert.NilError(t, err)
				assert.Equal(t, len(c.Status.Ports), 1)
			} else {
				assert.Assert(t, apierrors.IsNotFound(err), "want no mirror for the deleted container")
			}
		})
	}
}
