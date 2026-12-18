//go:build darwin || linux

// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

// qemuEnv names the variable that overrides the QEMU lookup on this host, or
// skips the test on an architecture where checkQEMU does not look for QEMU.
func qemuEnv(t *testing.T) string {
	t.Helper()
	switch goruntime.GOARCH {
	case "arm64":
		return "QEMU_SYSTEM_AARCH64"
	case "amd64":
		return "QEMU_SYSTEM_X86_64"
	}
	t.Skipf("no QEMU lookup on %s", goruntime.GOARCH)
	return ""
}

func TestCheckQEMU(t *testing.T) {
	env := qemuEnv(t)
	bin := t.TempDir()
	assert.NilError(t, os.WriteFile(filepath.Join(bin, "qemu-img"), nil, 0o755))
	t.Setenv("PATH", bin)

	exe, err := os.Executable()
	assert.NilError(t, err)
	t.Setenv(env, exe+" -debug")
	assert.NilError(t, checkQEMU(), "an executable named by the override is found")

	spaced := filepath.Join(t.TempDir(), "qemu system")
	assert.NilError(t, os.WriteFile(spaced, nil, 0o755))
	t.Setenv(env, `"`+spaced+`" -debug`)
	assert.NilError(t, checkQEMU(), "a quoted path with a space is one word")

	t.Setenv(env, "/nonexistent/qemu-system")
	err = checkQEMU()
	assert.Assert(t, err != nil)
	assert.Assert(t, strings.Contains(err.Error(), "stat /nonexistent/qemu-system: no such file or directory"), err)

	t.Setenv(env, exe)
	t.Setenv("PATH", t.TempDir())
	err = checkQEMU()
	assert.Assert(t, err != nil, "the emulator is found, but qemu-img is missing")
	assert.Assert(t, strings.Contains(err.Error(), `exec: "qemu-img": executable file not found in $PATH`), err)
	assert.NilError(t, checkQEMUEmulator(hostArch()), "the emulator check doesn't need qemu-img")

	// Lima's armv7l and ppc64le guests use QEMU's arm and ppc64 emulators.
	for arch, archEnv := range map[string]string{"armv7l": "QEMU_SYSTEM_ARM", "ppc64le": "QEMU_SYSTEM_PPC64"} {
		t.Setenv(archEnv, exe)
		assert.NilError(t, checkQEMUEmulator(arch), "$%s names the emulator for %s", archEnv, arch)
	}
}
