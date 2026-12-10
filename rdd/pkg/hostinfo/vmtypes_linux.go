// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

// DetectVMTypes lists the types for Linux, where QEMU is the only choice.
func DetectVMTypes() []VMType {
	return []VMType{vmTypeIf(VMTypeQEMU, checkQEMU(hostArch()))}
}
