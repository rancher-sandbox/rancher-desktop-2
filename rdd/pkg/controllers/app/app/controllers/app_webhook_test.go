// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/app/v1alpha1"
	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/hostinfo"
)

func TestAppValidator_validateVMType(t *testing.T) {
	t.Parallel()

	v := &AppValidator{detectVMTypes: func() []hostinfo.VMType {
		return []hostinfo.VMType{
			{Name: "vz", Available: true},
			{Name: "qemu", Reason: `exec: "qemu-system-aarch64": executable file not found in $PATH`},
		}
	}}

	tests := []struct {
		name    string
		vmType  string
		wantErr string
	}{
		{name: "unset selects the default type", vmType: ""},
		{name: "available type is accepted", vmType: "vz"},
		{
			name:    "unavailable type is rejected with the reason",
			vmType:  "qemu",
			wantErr: `spec.virtualMachine.vmType "qemu" is not available on this host: exec: "qemu-system-aarch64": executable file not found in $PATH`,
		},
		{
			name:    "type the host does not offer is rejected",
			vmType:  "wsl2",
			wantErr: `spec.virtualMachine.vmType "wsl2" is not supported on this host; supported VM types: vz, qemu`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := v.validateVMType(tt.vmType)
			if tt.wantErr == "" {
				assert.NilError(t, err)
			} else {
				assert.Error(t, err, tt.wantErr)
			}
		})
	}
}

// TestAppValidator_UnavailableVMType checks that the validator rejects an
// unavailable VM type when an App is created and when an update changes the
// type. An update that keeps the type passes.
func TestAppValidator_UnavailableVMType(t *testing.T) {
	t.Parallel()

	v := &AppValidator{detectVMTypes: func() []hostinfo.VMType {
		return []hostinfo.VMType{
			{Name: "vz", Available: true},
			{Name: "qemu", Reason: `exec: "qemu-system-aarch64": executable file not found in $PATH`},
		}
	}}
	withType := func(vmType string) *v1alpha1.App {
		app := &v1alpha1.App{}
		app.Spec.VirtualMachine.VMType = vmType
		return app
	}

	t.Run("a new App's type is checked", func(t *testing.T) {
		t.Parallel()
		_, err := v.ValidateCreate(t.Context(), withType("qemu"))
		assert.ErrorContains(t, err, "is not available on this host")
	})
	t.Run("a changed type is checked", func(t *testing.T) {
		t.Parallel()
		_, err := v.ValidateUpdate(t.Context(), withType("vz"), withType("qemu"))
		assert.ErrorContains(t, err, "is not available on this host")
	})
	t.Run("an unchanged type is not checked again", func(t *testing.T) {
		t.Parallel()
		_, err := v.ValidateUpdate(t.Context(), withType("qemu"), withType("qemu"))
		assert.NilError(t, err)
	})
	t.Run("an App being deleted is not checked", func(t *testing.T) {
		t.Parallel()
		deleting := withType("qemu")
		deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}
		_, err := v.ValidateUpdate(t.Context(), withType(""), deleting)
		assert.NilError(t, err)
	})
}

// allVMTypes offers every VM type as available, so that a test reaches the
// mount type check whatever the host.
func allVMTypes() []hostinfo.VMType {
	return []hostinfo.VMType{
		{Name: hostinfo.VMTypeVZ, Available: true},
		{Name: hostinfo.VMTypeQEMU, Available: true},
		{Name: hostinfo.VMTypeKrunkit, Available: true},
		{Name: hostinfo.VMTypeWSL2, Available: true},
	}
}

// rejectingVMType returns a VM type that does not accept mountType.
func rejectingVMType(t *testing.T, mountType string) string {
	t.Helper()
	vmTypes := hostinfo.AllVMTypes()
	i := slices.IndexFunc(vmTypes, func(vmType string) bool {
		return !slices.Contains(hostinfo.MountTypes(vmType), mountType)
	})
	assert.Assert(t, i >= 0, "every VM type accepts mount type %q", mountType)
	return vmTypes[i]
}

func TestAppValidator_ValidateCreate_MountType(t *testing.T) {
	t.Parallel()

	v := &AppValidator{detectVMTypes: allVMTypes}
	defaultMount := hostinfo.MountTypes(hostinfo.DefaultVMType())[0]
	vmType := rejectingVMType(t, defaultMount)
	withTypes := func(vmType, mountType string) *v1alpha1.App {
		app := &v1alpha1.App{}
		app.Spec.VirtualMachine.VMType = vmType
		app.Spec.VirtualMachine.MountType = mountType
		return app
	}

	_, err := v.ValidateCreate(t.Context(), withTypes("", ""))
	assert.NilError(t, err, "unset types select the defaults")

	_, err = v.ValidateCreate(t.Context(), withTypes("", defaultMount))
	assert.NilError(t, err, "the default VM type accepts its default mount type")

	_, err = v.ValidateCreate(t.Context(), withTypes(vmType, defaultMount))
	assert.ErrorContains(t, err, fmt.Sprintf("spec.virtualMachine.mountType %q is not supported by vmType %q; supported mount types: %s",
		defaultMount, vmType, strings.Join(hostinfo.MountTypes(vmType), ", ")))
}

// TestAppValidator_ValidateUpdate_VMTypeRejectsMountType checks that an update
// that changes only the VM type still validates the mount type in the spec.
func TestAppValidator_ValidateUpdate_VMTypeRejectsMountType(t *testing.T) {
	t.Parallel()

	v := &AppValidator{detectVMTypes: allVMTypes}
	defaultMount := hostinfo.MountTypes(hostinfo.DefaultVMType())[0]
	oldApp := &v1alpha1.App{}
	oldApp.Spec.VirtualMachine.MountType = defaultMount
	newApp := oldApp.DeepCopy()
	newApp.Spec.VirtualMachine.VMType = rejectingVMType(t, defaultMount)

	_, err := v.ValidateUpdate(t.Context(), oldApp, newApp)
	assert.ErrorContains(t, err, "spec.virtualMachine.mountType")
}

// TestAppValidator_ValidateUpdate_UnchangedTypesSkipMountType checks that the
// validator accepts an update that changes neither the VM type nor the mount
// type, even when the stored VM type rejects the stored mount type.
func TestAppValidator_ValidateUpdate_UnchangedTypesSkipMountType(t *testing.T) {
	t.Parallel()

	v := &AppValidator{}
	defaultMount := hostinfo.MountTypes(hostinfo.DefaultVMType())[0]
	oldApp := &v1alpha1.App{}
	oldApp.Spec.VirtualMachine.VMType = rejectingVMType(t, defaultMount)
	oldApp.Spec.VirtualMachine.MountType = defaultMount
	oldApp.Spec.Running = true
	newApp := oldApp.DeepCopy()
	newApp.Spec.Running = false

	_, err := v.ValidateUpdate(t.Context(), oldApp, newApp)
	assert.NilError(t, err)
}
