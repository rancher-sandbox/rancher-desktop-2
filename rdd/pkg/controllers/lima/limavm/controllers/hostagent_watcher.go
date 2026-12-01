// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	hostagentevents "github.com/lima-vm/lima/v2/pkg/hostagent/events"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"

	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/lima/v1alpha1"
	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/util/process"
)

// instancePhase represents the hostagent lifecycle as observed by the watcher.
type instancePhase string

const (
	phaseUnknown  instancePhase = ""
	phaseStarting instancePhase = "Starting"
	phaseRunning  instancePhase = "Running"
	phaseStopped  instancePhase = "Stopped"
)

// instanceState tracks the watcher goroutine for one VM, with its observed phase
// and port forwards.
type instanceState struct {
	mu           sync.RWMutex
	phase        instancePhase
	portForwards map[v1alpha1.PortForward]struct{} // active forwards from the hostagent's events
	cancel       context.CancelFunc                // cancels the watcher goroutine
	done         chan struct{}                     // closed when the watcher goroutine exits
	procExited   chan struct{}                     // closed when haCmd.Wait() returns (process dead)
	cmd          *exec.Cmd                         // hostagent process, for graceful shutdown
}

// startWatcher launches a goroutine that tails the hostagent event stream and
// tracks lifecycle phase transitions. It also reaps the hostagent process via
// haCmd.Wait(), preventing zombies and detecting unclean exits.
//
// The watcher writes phase changes to in-memory state only; the reconciler
// reads this state and writes K8s conditions.
func (r *LimaVMReconciler) startWatcher(ctx context.Context, name, namespace string, haCmd *exec.Cmd, instDir string, begin time.Time) {
	watchCtx, watchCancel := context.WithCancel(ctx)

	state := &instanceState{
		phase:        phaseStarting,
		portForwards: map[v1alpha1.PortForward]struct{}{},
		cancel:       watchCancel,
		done:         make(chan struct{}),
		procExited:   make(chan struct{}),
		cmd:          haCmd,
	}

	r.instanceStatesMu.Lock()
	r.instanceStates[name] = state
	r.instanceStatesMu.Unlock()

	go r.runWatcher(watchCtx, name, namespace, instDir, begin, state)
}

// runWatcher is the watcher goroutine. It races haCmd.Wait() against
// events.Watch() so that process exit is detected even without an Exiting event
// (e.g. SIGKILL).
func (r *LimaVMReconciler) runWatcher(ctx context.Context, name, namespace, instDir string, begin time.Time, state *instanceState) {
	logger := log.FromContext(ctx).WithValues("instance", name, "component", "watcher")
	defer close(state.done)

	// Reap the hostagent process in a sub-goroutine. haCmd.Wait() blocks until
	// the process exits and cannot be cancelled via context. This is safe because
	// every code path that cancels the watcher also kills the hostagent process
	// (stopInstance, shutdownAllHostagents, stopInstanceForcibly on delete), so this
	// goroutine always returns promptly after cancellation.
	// When the process exits, cancel the Watch context so events.Watch returns.
	waitCtx, waitCancel := context.WithCancel(ctx)
	defer waitCancel()
	go func() {
		err := state.cmd.Wait()
		close(state.procExited)
		if err != nil {
			logger.Info("Hostagent process exited with error", "error", err)
		} else {
			logger.Info("Hostagent process exited cleanly")
		}
		waitCancel()
	}()

	haStdoutPath := filepath.Join(instDir, filenames.HostAgentStdoutLog)
	haStderrPath := filepath.Join(instDir, filenames.HostAgentStderrLog)

	onEvent := func(ev hostagentevents.Event) bool {
		state.mu.Lock()
		defer state.mu.Unlock()

		// Apply port-forward events before the checks below. Lima copies its
		// current status into each port-forward event, so after boot the event
		// also has Running set, and the Running branch returns early.
		if pf := eventPortForward(ev); pf != nil {
			changed, err := state.applyPortForwardEvent(pf)
			if err != nil {
				logger.Info("Ignoring port-forward event", "error", err, "type", pf.Type,
					"protocol", pf.Protocol, "guestAddr", pf.GuestAddr, "hostAddr", pf.HostAddr)
			} else if changed {
				r.enqueueReconcile(ctx, name, namespace)
			}
		}

		// Note: ev.Status.Degraded is intentionally not handled here.
		// Lima's hostagent does not currently emit Degraded events, so there
		// is nothing to act on. If Lima adds Degraded support in the future,
		// we should map it to a condition (e.g. Running=True with a degraded reason).

		if ev.Status.Exiting {
			logger.Info("Hostagent exiting")
			state.phase = phaseStopped
			r.enqueueReconcile(ctx, name, namespace)
			return true // stop watching
		}
		if ev.Status.Running {
			if state.phase != phaseRunning {
				logger.Info("Hostagent running")
				state.phase = phaseRunning
				r.enqueueReconcile(ctx, name, namespace)
			}
			return false
		}
		if ev.Status.SSHLocalPort > 0 && state.phase != phaseRunning {
			if state.phase != phaseStarting {
				logger.Info("Hostagent starting", "sshLocalPort", ev.Status.SSHLocalPort)
				state.phase = phaseStarting
				r.enqueueReconcile(ctx, name, namespace)
			}
		}
		return false
	}

	if err := hostagentevents.Watch(waitCtx, haStdoutPath, haStderrPath, begin, false, onEvent); err != nil {
		// Context cancellation is expected (process exit or controller shutdown).
		if waitCtx.Err() == nil {
			logger.Error(err, "Event watcher failed")
		}
	}

	// Ensure phase is Stopped after Watch returns, regardless of reason. The
	// enqueue below takes ctx, not waitCtx. Process exit cancels waitCtx, and
	// this enqueue reports that exit, so with waitCtx it could give up without
	// sending.
	state.mu.Lock()
	if state.phase != phaseStopped {
		state.phase = phaseStopped
		state.mu.Unlock()
		r.enqueueReconcile(ctx, name, namespace)
	} else {
		state.mu.Unlock()
	}

	logger.Info("Watcher stopped")
}

// stopWatcher cancels the watcher goroutine and waits for it to finish.
func (r *LimaVMReconciler) stopWatcher(name string) {
	r.instanceStatesMu.RLock()
	state, ok := r.instanceStates[name]
	r.instanceStatesMu.RUnlock()
	if !ok {
		return
	}

	state.cancel()
	<-state.done

	r.instanceStatesMu.Lock()
	delete(r.instanceStates, name)
	r.instanceStatesMu.Unlock()
}

// getInstancePhase returns the current observed phase for a VM instance.
// Returns phaseUnknown if no watcher exists.
func (r *LimaVMReconciler) getInstancePhase(name string) instancePhase {
	r.instanceStatesMu.RLock()
	state, ok := r.instanceStates[name]
	r.instanceStatesMu.RUnlock()
	if !ok {
		return phaseUnknown
	}

	state.mu.RLock()
	defer state.mu.RUnlock()
	return state.phase
}

// eventPortForward returns ev's port-forward entry, or nil if ev has none or
// is a requirement-progress event. Lima copies its current status, including
// the last port-forward entry, into each requirement-progress event, and can
// write that copy to the event stream after a newer port-forward event.
// Applying the copy would undo the newer event. Lima clears RequirementProgress
// before it stores its status, so the event it emits for a port forward never
// has it.
func eventPortForward(ev hostagentevents.Event) *hostagentevents.PortForwardEvent {
	if ev.Status.RequirementProgress != nil {
		return nil
	}
	return ev.Status.PortForward
}

// applyPortForwardEvent updates the set of active forwards from one hostagent
// event and reports whether the set changed. The caller must hold s.mu.
func (s *instanceState) applyPortForwardEvent(ev *hostagentevents.PortForwardEvent) (bool, error) {
	var add bool
	switch ev.Type {
	case hostagentevents.PortForwardEventForwarding:
		add = true
	case hostagentevents.PortForwardEventStopping, hostagentevents.PortForwardEventFailed:
		add = false
	default:
		return false, nil
	}
	// The CRD enum allows only tcp and udp, and an entry with any other
	// protocol would fail the whole status patch.
	if ev.Protocol != "tcp" && ev.Protocol != "udp" {
		return false, fmt.Errorf("unsupported protocol %q", ev.Protocol)
	}
	hostIP, hostPort, err := splitHostPort(ev.HostAddr)
	if err != nil {
		return false, fmt.Errorf("host address: %w", err)
	}
	guestIP, guestPort, err := splitHostPort(ev.GuestAddr)
	if err != nil {
		return false, fmt.Errorf("guest address: %w", err)
	}
	entry := v1alpha1.PortForward{
		Protocol:  ev.Protocol,
		HostIP:    hostIP,
		HostPort:  hostPort,
		GuestIP:   guestIP,
		GuestPort: guestPort,
	}
	_, present := s.portForwards[entry]
	if add == present {
		return false, nil
	}
	if add {
		s.portForwards[entry] = struct{}{}
	} else {
		delete(s.portForwards, entry)
	}
	return true, nil
}

// splitHostPort splits an address such as "[::]:5355" into its IP and port.
func splitHostPort(addr string) (ip string, port int32, err error) {
	ip, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, err
	}
	n, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return "", 0, fmt.Errorf("port in %q: %w", addr, err)
	}
	return ip, int32(n), nil
}

// getPortForwards returns the active forwards for a VM instance, sorted by host
// port. Returns nil unless a watcher exists and the instance is starting or
// running.
func (r *LimaVMReconciler) getPortForwards(name string) []v1alpha1.PortForward {
	r.instanceStatesMu.RLock()
	state, ok := r.instanceStates[name]
	r.instanceStatesMu.RUnlock()
	if !ok {
		return nil
	}

	state.mu.RLock()
	defer state.mu.RUnlock()
	if state.phase != phaseStarting && state.phase != phaseRunning {
		return nil
	}
	var forwards []v1alpha1.PortForward
	for pf := range state.portForwards {
		forwards = append(forwards, pf)
	}
	slices.SortFunc(forwards, func(a, b v1alpha1.PortForward) int {
		return cmp.Or(
			cmp.Compare(a.HostPort, b.HostPort),
			cmp.Compare(a.Protocol, b.Protocol),
			cmp.Compare(a.HostIP, b.HostIP),
			cmp.Compare(a.GuestIP, b.GuestIP),
			cmp.Compare(a.GuestPort, b.GuestPort),
		)
	})
	return forwards
}

// waitForProcessExit waits for the hostagent process to exit. Returns true if
// the process exited, false if the context was cancelled first.
// Returns true immediately if no watcher exists for the instance.
func (r *LimaVMReconciler) waitForProcessExit(ctx context.Context, name string) bool {
	r.instanceStatesMu.RLock()
	state, ok := r.instanceStates[name]
	r.instanceStatesMu.RUnlock()
	if !ok {
		return true
	}
	select {
	case <-state.procExited:
		return true
	case <-ctx.Done():
		return false
	}
}

// signalHostagent sends a graceful shutdown signal (process.Interrupt) to the
// hostagent process. Returns false if no watcher exists, the process has already
// been reaped, or the signal could not be delivered.
func (r *LimaVMReconciler) signalHostagent(name string) bool {
	r.instanceStatesMu.RLock()
	state, ok := r.instanceStates[name]
	r.instanceStatesMu.RUnlock()
	if !ok || state.cmd == nil || state.cmd.Process == nil {
		return false
	}
	// Skip a process that has already been reaped. Once procExited is closed,
	// cmd.Wait() has released the OS handle and the PID may be reused, so there is
	// nothing safe to signal here.
	select {
	case <-state.procExited:
		return false
	default:
	}
	return process.Interrupt(process.HostagentInterruptKey(name), state.cmd.Process.Pid) == nil
}

// enqueueReconcile sends a GenericEvent to trigger a reconcile for the named VM.
// All LimaVMs share reconcileChan, so when the channel is full, the pending
// event may be for another VM. Dropping this event could then lose this VM's
// reconcile, so the send waits for room. It gives up when ctx is cancelled,
// because the controller stops reading the channel once the manager stops.
func (r *LimaVMReconciler) enqueueReconcile(ctx context.Context, name, namespace string) {
	vm := &v1alpha1.LimaVM{}
	vm.Name = name
	vm.Namespace = namespace

	select {
	case r.reconcileChan <- event.TypedGenericEvent[*v1alpha1.LimaVM]{Object: vm}:
	case <-ctx.Done():
	}
}
