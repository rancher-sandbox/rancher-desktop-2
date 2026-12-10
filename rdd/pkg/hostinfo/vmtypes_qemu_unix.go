//go:build darwin || linux

// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import "os/exec"

// checkQEMU looks for the QEMU system emulator for the host architecture and
// for qemu-img, so that rdd reports qemu as available only when Lima can find
// both.
func checkQEMU() error {
	if err := checkQEMUEmulator(hostArch()); err != nil {
		return err
	}
	// Lima's QEMU driver runs qemu-img to set up the VM's disk on its first
	// start. Lima doesn't read an override variable for qemu-img, so it always
	// runs qemu-img from PATH.
	_, err := exec.LookPath("qemu-img")
	return err
}
