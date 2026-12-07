//go:build darwin && arm64 && !external_krunkit && !no_vz

// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import "github.com/lima-vm/lima/v2/pkg/driver/krunkit"

func init() {
	limaDrivers[VMTypeKrunkit] = krunkit.New()
}
