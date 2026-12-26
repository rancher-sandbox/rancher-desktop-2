// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

// Command rd-image-copier copies the image records of docker (namespace moby)
// and nerdctl (namespace default) into containerd's k8s.io namespace, so
// Kubernetes pods can use those images.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	eventsapi "github.com/containerd/containerd/api/events"
	containerd "github.com/containerd/containerd/v2/client"
	"github.com/containerd/containerd/v2/core/events"
	"github.com/containerd/typeurl/v2"
	"github.com/coreos/go-systemd/v22/daemon"
)

const topicContainerDelete = "/containers/delete"

// eventFilters selects image events from the source namespaces, and image
// and container deletions in k8s.io. containerd matches an event when
// any filter matches.
func eventFilters() []string {
	filters := make([]string, 0, len(sourceNamespaces)+2)
	for _, ns := range sourceNamespaces {
		filters = append(filters, fmt.Sprintf(`topic~="^/images/",namespace==%q`, ns))
	}
	return append(filters,
		fmt.Sprintf(`topic=="/images/delete",namespace==%q`, destNamespace),
		fmt.Sprintf(`topic==%q,namespace==%q`, topicContainerDelete, destNamespace))
}

// imageName returns the image name of an image event, or "" for other events.
func imageName(env *events.Envelope) (string, error) {
	if !strings.HasPrefix(env.Topic, "/images/") {
		return "", nil
	}
	ev, err := typeurl.UnmarshalAny(env.Event)
	if err != nil {
		return "", fmt.Errorf("unmarshal %s event: %w", env.Topic, err)
	}
	switch e := ev.(type) {
	case *eventsapi.ImageCreate:
		return e.Name, nil
	case *eventsapi.ImageUpdate:
		return e.Name, nil
	case *eventsapi.ImageDelete:
		return e.Name, nil
	default:
		return "", fmt.Errorf("unexpected %s event type %T", env.Topic, ev)
	}
}

// notifyReady tells systemd that the startup pass is done, so that `systemctl
// start` and `systemctl restart` return only after it.
func notifyReady() error {
	if _, err := daemon.SdNotify(false, daemon.SdNotifyReady); err != nil {
		return fmt.Errorf("notify systemd: %w", err)
	}
	return nil
}

// run copies images into k8s.io until ctx ends. Without Kubernetes, it removes
// the copies instead and returns, because no pod can use them, and they would
// show up as duplicates in the containerd image list. The next start with
// Kubernetes copies the images again.
func run(ctx context.Context, address string, kubernetes bool) error {
	client, err := containerd.New(address)
	if err != nil {
		return fmt.Errorf("connect to containerd at %s: %w", address, err)
	}
	defer client.Close()

	c := newCopier(client)
	if !kubernetes {
		if err := c.removeCopies(ctx); err != nil {
			return err
		}
		return notifyReady()
	}
	// Subscribe before the startup pass, so that events sent while it runs
	// queue up until the loop below reads them. But Subscribe returns once it
	// has sent its request, so an event sent before containerd registers the
	// subscription doesn't reach the loop. When the startup pass missed that
	// change too, the change waits for a later event that covers it, or for
	// the copier's next start.
	envelopes, errs := client.EventService().Subscribe(ctx, eventFilters()...)
	if err := c.reconcileAll(ctx); err != nil {
		return err
	}
	if err := notifyReady(); err != nil {
		return err
	}
	retryTimer := time.NewTimer(0)
	defer retryTimer.Stop()
	for {
		if next, ok := c.nextRetry(); ok {
			retryTimer.Reset(time.Until(next))
		} else {
			retryTimer.Stop()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-retryTimer.C:
			c.retryDue(ctx)
		case err := <-errs:
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("event stream: %w", err)
		case env := <-envelopes:
			if env.Topic == topicContainerDelete {
				c.retryPending(ctx)
				continue
			}
			name, err := imageName(env)
			if err != nil {
				slog.ErrorContext(ctx, "failed to read event", "error", err)
				continue
			}
			if !copyable(name) {
				continue
			}
			// Reconcile a deletion in k8s.io too, such as one by kubelet's
			// image garbage collection, so a copy that docker or nerdctl
			// still has comes back.
			c.reconcileOrRetry(ctx, name)
		}
	}
}

func main() {
	address := flag.String("address", "/run/containerd/containerd.sock", "containerd socket")
	flag.Parse()
	// The unit reads KUBERNETES_ENABLED from /etc/sysconfig/rancher-desktop.
	kubernetes := os.Getenv("KUBERNETES_ENABLED") == "true"
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx, *address, kubernetes)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.ErrorContext(ctx, "rd-image-copier failed", "error", err)
		os.Exit(1)
	}
}
