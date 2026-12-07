//go:build darwin && !external_vz && !no_vz

// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import "github.com/lima-vm/lima/v2/pkg/driver/vz"

func init() {
	limaDrivers[VMTypeVZ] = vz.New()
}
