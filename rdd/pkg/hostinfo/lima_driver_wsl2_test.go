//go:build windows && !external_wsl2

// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import "github.com/lima-vm/lima/v2/pkg/driver/wsl2"

func init() {
	limaDrivers[VMTypeWSL2] = wsl2.New()
}
