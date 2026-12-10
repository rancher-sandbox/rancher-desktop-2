// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import (
	"os/exec"
	goruntime "runtime"
)

// DetectVMTypes lists the types for macOS. vz is part of the system, but
// QEMU and krunkit are separate installs.
func DetectVMTypes() []VMType {
	types := []VMType{
		{Name: VMTypeVZ, Available: true},
		vmTypeIf(VMTypeQEMU, checkQEMU(hostArch())),
	}
	// Lima builds its krunkit driver for Apple silicon only.
	if goruntime.GOARCH == "arm64" {
		_, err := exec.LookPath("krunkit")
		types = append(types, vmTypeIf(VMTypeKrunkit, err))
	}
	return types
}
