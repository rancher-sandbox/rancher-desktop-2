// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

// DetectVMTypes lists the types for Windows. Lima's QEMU driver supports
// Windows hosts, but rdd includes the driver only in its macOS and Linux
// builds (see drivers_qemu.go in pkg/controllers/lima/limavm). The Windows
// build also embeds the App VM's guest distro only as a WSL2 rootfs tarball.
// So this lists qemu as unavailable, and the App webhook shows the reason to
// a user who asks for qemu.
func DetectVMTypes() []VMType {
	return []VMType{
		vmTypeIf(VMTypeWSL2, nil),
		{Name: VMTypeQEMU, Reason: "rdd does not support QEMU on Windows yet"},
	}
}
