// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"gotest.tools/v3/assert"

	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/app/v1alpha1"
	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/hostinfo"
)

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

	v := &AppValidator{}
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

	v := &AppValidator{}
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
