// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

//go:build darwin && arm64 && !external_krunkit

package limavm

import (
	"context"

	"github.com/lima-vm/lima/v2/pkg/driver/krunkit"
	"github.com/lima-vm/lima/v2/pkg/registry"
)

// Lima ships krunkit as an external driver binary, and its package does not
// register itself like the other drivers do. This init registers it in-process
// instead. Lima's krunkit package compiles only for Apple silicon, which is why
// this file needs arm64.
func init() {
	registry.Register(context.Background(), krunkit.New())
}
