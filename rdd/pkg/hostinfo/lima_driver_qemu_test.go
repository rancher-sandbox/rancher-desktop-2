//go:build (darwin || linux) && !external_qemu

// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import "github.com/lima-vm/lima/v2/pkg/driver/qemu"

func init() {
	limaDrivers[VMTypeQEMU] = qemu.New()
}
