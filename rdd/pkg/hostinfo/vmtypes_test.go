// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import (
	goruntime "runtime"
	"slices"
	"testing"

	"github.com/lima-vm/lima/v2/pkg/driver"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limayaml"
	"gotest.tools/v3/assert"
)

// TestDetectVMTypesOffersDefault checks that DetectVMTypes lists the
// platform's default type. Otherwise the App webhook would reject an App spec
// that sets the default type explicitly.
func TestDetectVMTypesOffersDefault(t *testing.T) {
	offered := slices.ContainsFunc(DetectVMTypes(), func(vt VMType) bool { return vt.Name == DefaultVMType() })
	assert.Assert(t, offered, "DetectVMTypes does not list the default type %q", DefaultVMType())
}

func TestMountTypes(t *testing.T) {
	for _, vmType := range AllVMTypes() {
		assert.Assert(t, len(MountTypes(vmType)) > 0, vmType)
	}
	assert.Assert(t, MountTypes("hcs") == nil)
	qemuVirtiofs := slices.Contains(MountTypes(VMTypeQEMU), MountTypeVirtiofs)
	assert.Equal(t, qemuVirtiofs, goruntime.GOOS == "linux", "qemu accepts virtiofs only on Linux")
	qemu9p := slices.Contains(MountTypes(VMTypeQEMU), MountType9p)
	assert.Equal(t, qemu9p, goruntime.GOOS != "windows", "qemu accepts 9p everywhere but Windows")
}

// limaDrivers holds the Lima drivers that rdd builds in on this OS, keyed by
// VM type. Each lima_driver_*_test.go file adds one driver, under the same
// build tags as the matching drivers_*.go file in
// rdd/pkg/controllers/lima/limavm.
var limaDrivers = map[string]driver.Driver{}

// TestMountTypesDefaultMatchesLima checks that the first mount type in
// MountTypes is each Lima driver's default, so a Lima bump that changes a
// default fails here.
func TestMountTypesDefaultMatchesLima(t *testing.T) {
	assert.Assert(t, len(limaDrivers) > 0)
	for vmType, drv := range limaDrivers {
		t.Run(vmType, func(t *testing.T) {
			cfg, err := limayaml.Load(t.Context(), []byte("vmType: "+vmType+"\n"), "lima.yaml")
			assert.NilError(t, err)
			inst := &limatype.Instance{Dir: t.TempDir(), Config: cfg}
			// Some drivers check the host after they fill the defaults, so
			// the mount type can be set even when Configure fails.
			_, err = drv.Configure(t.Context(), inst)
			assert.Assert(t, inst.Config.MountType != nil, "the %s driver left the mount type unset: %v", vmType, err)
			assert.Equal(t, *inst.Config.MountType, MountTypes(vmType)[0])
		})
	}
}
