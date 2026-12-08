// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	containerdclient "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/containers"
	"gotest.tools/v3/assert"

	containersv1alpha1 "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/containers/v1alpha1"
)

func TestMapContainerdProcessStatus(t *testing.T) {
	tests := []struct {
		input containerdclient.ProcessStatus
		want  containersv1alpha1.ContainerStatusValue
	}{
		{containerdclient.Created, containersv1alpha1.ContainerStatusCreated},
		{containerdclient.Running, containersv1alpha1.ContainerStatusRunning},
		{containerdclient.Stopped, containersv1alpha1.ContainerStatusExited},
		{containerdclient.Paused, containersv1alpha1.ContainerStatusPaused},
		{containerdclient.Pausing, containersv1alpha1.ContainerStatusPausing},
		// A status containerd adds later must not fail CRD validation.
		{containerdclient.ProcessStatus("something-new"), containersv1alpha1.ContainerStatusUnknown},
	}
	for _, tc := range tests {
		t.Run(string(tc.input), func(t *testing.T) {
			assert.Equal(t, mapContainerdProcessStatus(tc.input), tc.want)
		})
	}
}

func TestContainerdProcessArgs(t *testing.T) {
	t.Run("returns the full command line", func(t *testing.T) {
		got, err := containerdProcessArgs(
			specRecord(`{"process":{"args":["/bin/sh","-c","echo hi"]}}`))
		assert.NilError(t, err)
		assert.DeepEqual(t, got, []string{"/bin/sh", "-c", "echo hi"})
	})

	t.Run("reports a record with no spec", func(t *testing.T) {
		_, err := containerdProcessArgs(containers.Container{ID: "test"})
		assert.ErrorContains(t, err, "no runtime spec")
	})

	t.Run("reports a spec with no process", func(t *testing.T) {
		_, err := containerdProcessArgs(specRecord(`{}`))
		assert.ErrorContains(t, err, "no process")
	})

	t.Run("reports an unparsable spec", func(t *testing.T) {
		_, err := containerdProcessArgs(specRecord("not json"))
		assert.ErrorContains(t, err, "failed to unmarshal runtime spec")
	})
}

// portsRecord wraps a nerdctl/ports label the way nerdctl writes it.
func portsRecord(label string) containers.Container {
	return containers.Container{ID: "test", Labels: map[string]string{"nerdctl/ports": label}}
}

func TestContainerdPorts(t *testing.T) {
	t.Run("no label yields no ports", func(t *testing.T) {
		got, err := containerdPorts(containers.Container{ID: "test"})
		assert.NilError(t, err)
		assert.Equal(t, len(got), 0)
	})

	t.Run("names a port the way Docker does", func(t *testing.T) {
		got, err := containerdPorts(portsRecord(
			`[{"HostPort":8080,"ContainerPort":80,"Protocol":"tcp","HostIP":"0.0.0.0"}]`))
		assert.NilError(t, err)
		assert.Equal(t, len(got), 1)
		assert.Equal(t, *got[0].Name, "80/tcp")
		assert.Equal(t, len(got[0].Bindings), 1)
		assert.Equal(t, *got[0].Bindings[0].HostPort, "8080")
		assert.Equal(t, *got[0].Bindings[0].HostIP, "0.0.0.0")
	})

	t.Run("groups dual-stack bindings under one name", func(t *testing.T) {
		got, err := containerdPorts(portsRecord(
			`[{"HostPort":8080,"ContainerPort":80,"Protocol":"tcp","HostIP":"::"},
			  {"HostPort":8080,"ContainerPort":80,"Protocol":"tcp","HostIP":"0.0.0.0"}]`))
		assert.NilError(t, err)
		assert.Equal(t, len(got), 1)
		assert.Equal(t, len(got[0].Bindings), 2)
		// Sorted by HostIP, so the order nerdctl emitted does not leak through.
		assert.Equal(t, *got[0].Bindings[0].HostIP, "0.0.0.0")
		assert.Equal(t, *got[0].Bindings[1].HostIP, "::")
	})

	t.Run("sorts names so repeated syncs produce the same object", func(t *testing.T) {
		got, err := containerdPorts(portsRecord(
			`[{"HostPort":9,"ContainerPort":90,"Protocol":"udp","HostIP":"0.0.0.0"},
			  {"HostPort":8,"ContainerPort":80,"Protocol":"tcp","HostIP":"0.0.0.0"}]`))
		assert.NilError(t, err)
		assert.DeepEqual(t, []string{*got[0].Name, *got[1].Name}, []string{"80/tcp", "90/udp"})
	})

	t.Run("reports an unparsable label", func(t *testing.T) {
		_, err := containerdPorts(portsRecord("not json"))
		assert.ErrorContains(t, err, "failed to unmarshal nerdctl/ports")
	})
}

// newPortsWatcher returns a watcher whose guest file reads and re-syncs are
// replaced; synced receives the ID of each container applied again.
func newPortsWatcher(t *testing.T, read func(string) ([]byte, error)) (w *containerdWatcher, synced chan string) {
	t.Helper()
	synced = make(chan string, 4)
	w = &containerdWatcher{ctx: t.Context()}
	w.initPorts()
	w.readGuestFile = func(_ context.Context, path string) ([]byte, error) {
		return read(path)
	}
	w.resync = func(_ context.Context, _, id string) error {
		synced <- id
		return nil
	}
	return w, synced
}

func TestContainerdPortsFromNetworkConfig(t *testing.T) {
	const config = `{"portMappings":[{"HostPort":8080,"ContainerPort":80,"Protocol":"tcp","HostIP":"0.0.0.0"}]}`
	info := containers.Container{ID: "test", Labels: map[string]string{
		"nerdctl/state-dir": "/var/lib/nerdctl/x/containers/default/test",
	}}

	t.Run("reads the file in the background, then serves it from the cache", func(t *testing.T) {
		reads := 0
		release := make(chan struct{})
		w, synced := newPortsWatcher(t, func(path string) ([]byte, error) {
			reads++
			assert.Equal(t, path, "/var/lib/nerdctl/x/containers/default/test/network-config.json")
			<-release
			return []byte(config), nil
		})

		// The first call must not wait for the read.
		got, err := w.containerdPorts("default-test", "default", info)
		assert.NilError(t, err)
		assert.Equal(t, len(got), 0)
		// A second event while the read runs starts no second read.
		_, err = w.containerdPorts("default-test", "default", info)
		assert.NilError(t, err)
		close(release)
		assert.Equal(t, <-synced, "test")

		for range 2 {
			got, err = w.containerdPorts("default-test", "default", info)
			assert.NilError(t, err)
			assert.Equal(t, len(got), 1)
			assert.Equal(t, *got[0].Name, "80/tcp")
		}
		assert.Equal(t, reads, 1)

		w.forgetContainer("default-test")
		assert.Equal(t, len(w.portsCache), 0)
	})

	t.Run("the label wins over the file", func(t *testing.T) {
		w, _ := newPortsWatcher(t, func(path string) ([]byte, error) {
			t.Errorf("read %s although the label is set", path)
			return nil, errors.New("unexpected read")
		})
		labeled := portsRecord(`[{"HostPort":1,"ContainerPort":2,"Protocol":"udp","HostIP":"::"}]`)
		labeled.Labels["nerdctl/state-dir"] = "/unused"
		got, err := w.containerdPorts("other", "default", labeled)
		assert.NilError(t, err)
		assert.Equal(t, *got[0].Name, "2/udp")
	})

	t.Run("a container without a state dir reads nothing", func(t *testing.T) {
		// CRI and buildkit containers carry no nerdctl labels.
		w, _ := newPortsWatcher(t, func(path string) ([]byte, error) {
			t.Errorf("read %s for a container without nerdctl/state-dir", path)
			return nil, errors.New("unexpected read")
		})
		got, err := w.containerdPorts("k8s.io-pod", "k8s.io", containers.Container{ID: "pod"})
		assert.NilError(t, err)
		assert.Equal(t, len(got), 0)
		assert.Equal(t, len(w.portsPending), 0)
	})

	t.Run("a missing file is cached as no ports", func(t *testing.T) {
		w, _ := newPortsWatcher(t, func(string) ([]byte, error) { return nil, nil })
		mappings, err := w.readNetworkConfig("x")
		assert.NilError(t, err)
		assert.Equal(t, len(mappings), 0)
	})

	t.Run("a read failure is not cached", func(t *testing.T) {
		w, _ := newPortsWatcher(t, func(string) ([]byte, error) { return nil, errors.New("boom") })
		_, err := w.readNetworkConfig("x")
		assert.ErrorContains(t, err, "boom")
		w.portsPending["n"] = true
		w.loadPorts("n", "default", "test", "/s")
		assert.Equal(t, len(w.portsCache), 0)
		assert.Equal(t, len(w.portsPending), 0)
	})

	t.Run("an unparsable file reports an error and is not cached", func(t *testing.T) {
		w, _ := newPortsWatcher(t, func(string) ([]byte, error) { return []byte("{"), nil })
		_, err := w.readNetworkConfig("x")
		assert.ErrorContains(t, err, "failed to unmarshal network-config.json")
		w.portsPending["n"] = true
		w.loadPorts("n", "default", "test", "/s")
		assert.Equal(t, len(w.portsCache), 0)
	})

	t.Run("a read that finishes after the delete event caches nothing", func(t *testing.T) {
		w, synced := newPortsWatcher(t, func(string) ([]byte, error) { return []byte(config), nil })
		w.portsPending["default-test"] = true
		w.forgetContainer("default-test")
		w.loadPorts("default-test", "default", "test", "/s")
		assert.Equal(t, len(w.portsCache), 0)
		assert.Equal(t, len(synced), 0)
	})

	t.Run("at most guestReadLimit reads run at once", func(t *testing.T) {
		var inFlight, peak atomic.Int32
		release := make(chan struct{})
		w, _ := newPortsWatcher(t, func(string) ([]byte, error) {
			n := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			<-release
			return nil, nil
		})
		var wg sync.WaitGroup
		for i := range guestReadLimit * 3 {
			name := fmt.Sprintf("c%d", i)
			w.portsPending[name] = true
			wg.Add(1)
			go func() {
				defer wg.Done()
				w.loadPorts(name, "default", name, "/s")
			}()
		}
		time.Sleep(100 * time.Millisecond)
		close(release)
		wg.Wait()
		assert.Equal(t, int(peak.Load()), guestReadLimit)
	})
	t.Run("a queued resync gives up once the watcher is gone", func(t *testing.T) {
		returns := func(what string, w *containerdWatcher) {
			t.Helper()
			finished := make(chan struct{})
			go func() {
				_ = w.queueResync(w.ctx, "default", "test")
				close(finished)
			}()
			select {
			case <-finished:
			case <-time.After(time.Second):
				t.Errorf("a resync queued %s is still blocked", what)
			}
		}

		// The initial full sync failed, so run never started.
		ctx, cancel := context.WithCancel(t.Context())
		failed := &containerdWatcher{ctx: ctx, done: make(chan struct{})}
		failed.initPorts()
		cancel()
		returns("after the initial full sync failed", failed)

		// run returned on its own and left the context live.
		exited := &containerdWatcher{ctx: t.Context(), done: make(chan struct{})}
		exited.initPorts()
		close(exited.done)
		returns("after run returned", exited)
	})
}
