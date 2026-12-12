// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

// DetectVMTypes lists the types for Windows, where wsl2 is the only one with
// a guest image.
func DetectVMTypes() []VMType {
	return []VMType{vmTypeIf(VMTypeWSL2, nil)}
}
