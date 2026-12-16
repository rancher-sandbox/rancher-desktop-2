//go:build darwin || linux

// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import (
	"fmt"
	"os"
	"os/exec"
	goruntime "runtime"
	"strings"

	"github.com/mattn/go-shellwords"
)

// checkQEMU looks for the QEMU system emulator for the host architecture and
// for qemu-img, so that rdd reports qemu as available only when Lima can find
// both. When $QEMU_SYSTEM_<ARCH> is set, Lima runs the executable that it names
// instead of qemu-system-<arch>, and looks a bare name up in PATH. Lima splits
// the value into words with shellwords, so this does too.
func checkQEMU() error {
	arch := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[goruntime.GOARCH]
	if arch == "" {
		return fmt.Errorf("rdd does not support QEMU on %s", goruntime.GOARCH)
	}
	exe := "qemu-system-" + arch
	envName := "QEMU_SYSTEM_" + strings.ToUpper(arch)
	words, err := shellwords.Parse(os.Getenv(envName))
	if err != nil {
		return fmt.Errorf("failed to parse $%s: %w", envName, err)
	}
	if len(words) > 0 {
		exe = words[0]
	}
	if _, err = exec.LookPath(exe); err != nil {
		return err
	}
	// Lima's QEMU driver runs qemu-img to set up the VM's disk on its first
	// start. Lima doesn't read an override variable for qemu-img, so it always
	// runs qemu-img from PATH.
	_, err = exec.LookPath("qemu-img")
	return err
}
