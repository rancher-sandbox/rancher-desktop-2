// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"context"
	"testing"
	"time"

	hostagentevents "github.com/lima-vm/lima/v2/pkg/hostagent/events"
	"gotest.tools/v3/assert"

	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/lima/v1alpha1"
)

func TestEnqueueReconcileKeepsEveryVM(t *testing.T) {
	r := &LimaVMReconciler{reconcileChan: make(chan event.TypedGenericEvent[*v1alpha1.LimaVM], 1)}
	// The first event fills the channel, so the send for VM b has to wait for a
	// receive instead of dropping b's event.
	r.enqueueReconcile(t.Context(), "a", "ns")
	sent := make(chan struct{})
	go func() {
		r.enqueueReconcile(t.Context(), "b", "ns")
		close(sent)
	}()
	select {
	case <-sent:
		assert.Assert(t, false, "enqueueReconcile returned while the channel was full")
	case <-time.After(100 * time.Millisecond):
	}
	var names []string
	for range 2 {
		select {
		case ev := <-r.reconcileChan:
			names = append(names, ev.Object.Name)
		case <-time.After(5 * time.Second):
			assert.Assert(t, false, "timed out after receiving %v", names)
		}
	}
	assert.DeepEqual(t, names, []string{"a", "b"})
}

func TestEnqueueReconcileReturnsOnCancel(t *testing.T) {
	r := &LimaVMReconciler{reconcileChan: make(chan event.TypedGenericEvent[*v1alpha1.LimaVM], 1)}
	r.enqueueReconcile(t.Context(), "a", "ns")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	sent := make(chan struct{})
	go func() {
		r.enqueueReconcile(ctx, "b", "ns")
		close(sent)
	}()
	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		assert.Assert(t, false, "enqueueReconcile blocked after its context was cancelled")
	}
}

func TestApplyPortForwardEvent(t *testing.T) {
	forwarding := func(protocol, guestAddr, hostAddr string) *hostagentevents.PortForwardEvent {
		return &hostagentevents.PortForwardEvent{
			Type:      hostagentevents.PortForwardEventForwarding,
			Protocol:  protocol,
			GuestAddr: guestAddr,
			HostAddr:  hostAddr,
		}
	}
	ipv4 := v1alpha1.PortForward{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 5355, GuestIP: "0.0.0.0", GuestPort: 5355}
	// newState returns a state that already holds the IPv4 entry.
	newState := func(t *testing.T) *instanceState {
		t.Helper()
		state := &instanceState{portForwards: map[v1alpha1.PortForward]struct{}{}}
		changed, err := state.applyPortForwardEvent(forwarding("tcp", "0.0.0.0:5355", "0.0.0.0:5355"))
		assert.NilError(t, err)
		assert.Assert(t, changed)
		assert.DeepEqual(t, state.portForwards, map[v1alpha1.PortForward]struct{}{ipv4: {}})
		return state
	}

	t.Run("forwarding adds an IPv6 entry for the same host address", func(t *testing.T) {
		state := newState(t)
		changed, err := state.applyPortForwardEvent(forwarding("tcp", "[::]:5355", "0.0.0.0:5355"))
		assert.NilError(t, err)
		assert.Assert(t, changed)
		ipv6 := v1alpha1.PortForward{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 5355, GuestIP: "::", GuestPort: 5355}
		assert.DeepEqual(t, state.portForwards, map[v1alpha1.PortForward]struct{}{ipv4: {}, ipv6: {}})
	})

	t.Run("repeated forwarding reports no change", func(t *testing.T) {
		state := newState(t)
		changed, err := state.applyPortForwardEvent(forwarding("tcp", "0.0.0.0:5355", "0.0.0.0:5355"))
		assert.NilError(t, err)
		assert.Assert(t, !changed)
		assert.Equal(t, len(state.portForwards), 1)
	})

	for _, eventType := range []hostagentevents.PortForwardEventType{
		hostagentevents.PortForwardEventStopping,
		hostagentevents.PortForwardEventFailed,
	} {
		t.Run(string(eventType)+" removes the entry", func(t *testing.T) {
			state := newState(t)
			ev := forwarding("tcp", "0.0.0.0:5355", "0.0.0.0:5355")
			ev.Type = eventType
			changed, err := state.applyPortForwardEvent(ev)
			assert.NilError(t, err)
			assert.Assert(t, changed)
			assert.Equal(t, len(state.portForwards), 0)
		})
	}

	t.Run("stopping an absent entry reports no change", func(t *testing.T) {
		state := newState(t)
		ev := forwarding("tcp", "0.0.0.0:8080", "0.0.0.0:8080")
		ev.Type = hostagentevents.PortForwardEventStopping
		changed, err := state.applyPortForwardEvent(ev)
		assert.NilError(t, err)
		assert.Assert(t, !changed)
		assert.Equal(t, len(state.portForwards), 1)
	})

	t.Run("not-forwarding reports no change", func(t *testing.T) {
		state := newState(t)
		changed, err := state.applyPortForwardEvent(&hostagentevents.PortForwardEvent{
			Type:      hostagentevents.PortForwardEventNotForwarding,
			Protocol:  "tcp",
			GuestAddr: "0.0.0.0:22",
		})
		assert.NilError(t, err)
		assert.Assert(t, !changed)
		assert.Equal(t, len(state.portForwards), 1)
	})

	t.Run("unsupported protocol is an error", func(t *testing.T) {
		state := newState(t)
		_, err := state.applyPortForwardEvent(forwarding("sctp", "0.0.0.0:80", "0.0.0.0:80"))
		assert.ErrorContains(t, err, "unsupported protocol")
		assert.Equal(t, len(state.portForwards), 1)
	})

	t.Run("unparsable address is an error", func(t *testing.T) {
		state := newState(t)
		_, err := state.applyPortForwardEvent(forwarding("tcp", "0.0.0.0", "0.0.0.0:80"))
		assert.ErrorContains(t, err, "guest address")
		assert.Equal(t, len(state.portForwards), 1)
	})
}

func TestEventPortForward(t *testing.T) {
	pf := &hostagentevents.PortForwardEvent{
		Type:      hostagentevents.PortForwardEventForwarding,
		Protocol:  "tcp",
		GuestAddr: "0.0.0.0:80",
		HostAddr:  "0.0.0.0:80",
	}
	ev := hostagentevents.Event{Status: hostagentevents.Status{Running: true, PortForward: pf}}
	assert.Equal(t, eventPortForward(ev), pf)

	ev.Status.RequirementProgress = &hostagentevents.RequirementProgress{}
	assert.Assert(t, eventPortForward(ev) == nil, "a requirement-progress event repeats an older port-forward entry")
}

func TestGetPortForwards(t *testing.T) {
	newReconciler := func(phase instancePhase, forwards ...v1alpha1.PortForward) *LimaVMReconciler {
		state := &instanceState{phase: phase, portForwards: map[v1alpha1.PortForward]struct{}{}}
		for _, pf := range forwards {
			state.portForwards[pf] = struct{}{}
		}
		return &LimaVMReconciler{instanceStates: map[string]*instanceState{"rd": state}}
	}
	sorted := []v1alpha1.PortForward{
		{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 80, GuestIP: "0.0.0.0", GuestPort: 80},
		{Protocol: "tcp", HostIP: "127.0.0.1", HostPort: 80, GuestIP: "0.0.0.0", GuestPort: 80},
		{Protocol: "udp", HostIP: "0.0.0.0", HostPort: 80, GuestIP: "0.0.0.0", GuestPort: 80},
		{Protocol: "udp", HostIP: "0.0.0.0", HostPort: 80, GuestIP: "::", GuestPort: 80},
		{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 5355, GuestIP: "0.0.0.0", GuestPort: 53},
		{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 5355, GuestIP: "0.0.0.0", GuestPort: 5355},
	}

	t.Run("running instance returns sorted forwards", func(t *testing.T) {
		r := newReconciler(phaseRunning, sorted[3], sorted[5], sorted[0], sorted[4], sorted[2], sorted[1])
		assert.DeepEqual(t, r.getPortForwards("rd"), sorted)
	})

	t.Run("stopped instance returns nil", func(t *testing.T) {
		r := newReconciler(phaseStopped, sorted...)
		assert.Assert(t, r.getPortForwards("rd") == nil)
	})

	t.Run("unknown instance returns nil", func(t *testing.T) {
		r := newReconciler(phaseRunning, sorted...)
		assert.Assert(t, r.getPortForwards("other") == nil)
	})
}
