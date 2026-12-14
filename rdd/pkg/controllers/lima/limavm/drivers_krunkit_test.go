// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

//go:build darwin && arm64 && !external_krunkit && !no_vz

package limavm

import (
	"testing"

	"github.com/lima-vm/lima/v2/pkg/registry"
)

func TestKrunkitDriverIsInternal(t *testing.T) {
	if got := registry.CheckInternalOrExternal("krunkit"); got != registry.Internal {
		t.Errorf(`CheckInternalOrExternal("krunkit") = %q, want %q`, got, registry.Internal)
	}
}
