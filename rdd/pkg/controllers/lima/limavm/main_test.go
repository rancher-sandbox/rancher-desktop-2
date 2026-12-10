// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package limavm

import (
	"os"
	"testing"
)

// TestMain points LIMA_HOME at an empty directory. limayaml.Load merges
// _config/default.yaml and _config/override.yaml from LIMA_HOME into each
// template, so a developer's own Lima config would change the tests' results.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "limavm-test")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("LIMA_HOME", dir); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
