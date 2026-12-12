// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

// Package vmsize converts Kubernetes quantities into sizes that VM drivers
// accept.
package vmsize

import "k8s.io/apimachinery/pkg/api/resource"

const mib = 1 << 20

// MemoryBytes returns q in bytes, rounded up to a whole number of MiB.
//
// VZ refuses a memory size that is not a whole number of MiB. Lima's QEMU
// driver needs one too when it shares directories over virtiofs. Lima
// truncates the size to whole MiB for QEMU's -m option but sizes the shared
// memory file in exact bytes, and QEMU refuses to start when the two differ.
// A whole number of MiB passes through both unchanged.
//
// Rounding up rather than down gives the VM at least the memory that was asked
// for.
func MemoryBytes(q resource.Quantity) int64 {
	return (q.Value() + mib - 1) / mib * mib
}
