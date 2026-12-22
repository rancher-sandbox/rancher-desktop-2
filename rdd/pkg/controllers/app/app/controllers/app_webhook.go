// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"context"
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
	ctrlwebhookadmission "sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/app/v1alpha1"
	k3sversionscontrollers "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/controllers/app/k3sversions/controllers"
	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/hostinfo"
)

const (
	minMemoryBytes = 2 * 1024 * 1024 * 1024 // 2 GiB
	// maxDefaultMemoryBytes caps the memory the defaulter picks. The defaulter
	// uses 25% of host memory but never more than this (matching RD1 settings).
	maxDefaultMemoryBytes = 6 * 1024 * 1024 * 1024 // 6 GiB
)

// AppValidator validates App resources via admission webhook.
//
// The App controller copies the App's VM, container engine and Kubernetes
// settings into the LimaVM template, and ConfigMapValidator in
// pkg/controllers/lima/limavm checks that template again. If only
// ConfigMapValidator rejects a value, the App keeps the value, but its LimaVM
// doesn't get it. So when either webhook gets a new check for one of these
// settings, compare it with the other webhook's rules.
type AppValidator struct {
	supportedK8sVersions map[string]string
	hostInfo             HostInfo
	// detectVMTypes runs for each check instead of once at startup, so the
	// webhook accepts QEMU when it was installed after rdd started.
	detectVMTypes func() []hostinfo.VMType
}

// NewAppValidator returns a new AppValidator using the given k3s channel
// information.  hostInfo provides the upper bounds for CPU and memory validation.
func NewAppValidator(versions k3sversionscontrollers.K3sVersions, hostInfo HostInfo) *AppValidator {
	return &AppValidator{
		supportedK8sVersions: versions.Versions,
		hostInfo:             hostInfo,
		detectVMTypes:        hostinfo.DetectVMTypes,
	}
}

// ValidateCreate validates a new App resource.
func (v *AppValidator) ValidateCreate(_ context.Context, obj *v1alpha1.App) (ctrlwebhookadmission.Warnings, error) {
	warnings, err := v.validate(obj)
	if err != nil {
		return warnings, err
	}
	if err := v.validateVMType(obj.Spec.VirtualMachine.VMType); err != nil {
		return warnings, err
	}
	return warnings, validateMountType(obj.Spec.VirtualMachine)
}

// ValidateUpdate validates an updated App resource.
func (v *AppValidator) ValidateUpdate(_ context.Context, oldObj, newObj *v1alpha1.App) (ctrlwebhookadmission.Warnings, error) {
	// To finish deleting an App, the App controller updates it to remove its
	// finalizer. If a spec check rejected that update, the App would never go
	// away.
	if !newObj.DeletionTimestamp.IsZero() {
		return nil, nil
	}
	warnings, err := v.validate(newObj)
	if err != nil {
		return warnings, err
	}
	// The App controller patches each accepted update into the LimaVM
	// template, so checkTemplateHostTypes must also skip the checks for
	// unchanged fields.
	oldVM, newVM := oldObj.Spec.VirtualMachine, newObj.Spec.VirtualMachine
	// Check the VM type only when it changes. A type that stops being available
	// after it was chosen, say because the user uninstalled QEMU, must not
	// block other updates, such as starting or stopping the App.
	if newVM.VMType != oldVM.VMType {
		if err := v.validateVMType(newVM.VMType); err != nil {
			return warnings, err
		}
	}
	// Check the mount type when either type changes, because a new VM type
	// may not accept the mount type already in the spec. An update that
	// changes neither type skips the check. Otherwise, after an rdd upgrade
	// that stops accepting the stored pair, every update would fail, even one
	// that only stops the App.
	if newVM.VMType != oldVM.VMType || newVM.MountType != oldVM.MountType {
		return warnings, validateMountType(newVM)
	}
	return warnings, nil
}

// ValidateDelete is a no-op; App deletion is governed by the cleanup finalizer.
func (v *AppValidator) ValidateDelete(_ context.Context, _ *v1alpha1.App) (ctrlwebhookadmission.Warnings, error) {
	return nil, nil
}

func (v *AppValidator) validate(app *v1alpha1.App) (ctrlwebhookadmission.Warnings, error) {
	k8s := app.Spec.Kubernetes
	if k8s.Enabled && k8s.Version == "" {
		return nil, errors.New("spec.kubernetes.version must not be empty when spec.kubernetes.enabled is true")
	}

	if k8s.Version != "" {
		if _, ok := v.supportedK8sVersions[k8s.Version]; !ok {
			return nil, fmt.Errorf("spec.kubernetes.version %q is not supported; see the bundled k3s-versions.json for valid versions", k8s.Version)
		}
	}

	if err := v.validateVirtualMachine(app.Spec.VirtualMachine); err != nil {
		return nil, err
	}

	return nil, nil
}

func (v *AppValidator) validateVirtualMachine(vm v1alpha1.VirtualMachineSpec) error {
	if vm.CPUs < 0 {
		return fmt.Errorf("spec.virtualMachine.cpus %d must not be negative", vm.CPUs)
	}
	// cpus == 0 only reaches the validator when the mutating webhook is bypassed;
	// normally AppDefaulter fills in a concrete count first. Only an explicit
	// positive request is checked against the host.
	if vm.CPUs > 0 && v.hostInfo.CPUs > 0 && vm.CPUs > v.hostInfo.CPUs {
		return fmt.Errorf("spec.virtualMachine.cpus %d exceeds the host CPU count of %d", vm.CPUs, v.hostInfo.CPUs)
	}

	if vm.Memory != nil {
		memBytes := vm.Memory.Value()
		if memBytes < minMemoryBytes {
			minQ := resource.NewQuantity(minMemoryBytes, resource.BinarySI)
			return fmt.Errorf("spec.virtualMachine.memory %v is less than the minimum of %v", vm.Memory, minQ)
		}
		if v.hostInfo.Memory > 0 && memBytes > v.hostInfo.Memory {
			maxQ := resource.NewQuantity(v.hostInfo.Memory, resource.BinarySI)
			return fmt.Errorf("spec.virtualMachine.memory %v exceeds the host memory of %v", vm.Memory, maxQ)
		}
	}

	return nil
}

// validateVMType rejects a type that the host does not offer or cannot run
// right now. An empty type selects hostinfo.DefaultVMType and passes
// unchecked; the LimaVM template webhook checks that default.
func (v *AppValidator) validateVMType(vmType string) error {
	if vmType == "" {
		return nil
	}
	if err := hostinfo.CheckVMType(v.detectVMTypes(), vmType); err != nil {
		return fmt.Errorf("spec.virtualMachine.vmType %w", err)
	}
	return nil
}

// validateMountType rejects a mount type that the VM type does not accept.
// Without this check, Lima would reject most mismatches only when the VM
// starts, and would start a vz VM with the wsl2 mount type without host
// mounts. An empty mount type selects the VM type's default.
func validateMountType(vm v1alpha1.VirtualMachineSpec) error {
	vmType := hostinfo.VMTypeOrDefault(vm.VMType)
	if err := hostinfo.CheckMountType(vmType, vm.MountType); err != nil {
		return fmt.Errorf("spec.virtualMachine.mountType %w", err)
	}
	return nil
}
