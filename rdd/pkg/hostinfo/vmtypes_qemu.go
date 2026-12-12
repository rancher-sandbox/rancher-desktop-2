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

// checkQEMU looks for the QEMU system emulator for arch, a Lima arch name,
// so that rdd reports qemu as usable only when Lima can find the emulator.
// When $QEMU_SYSTEM_<ARCH> is set, Lima runs the executable that it names
// instead of qemu-system-<arch>, and looks a bare name up in PATH. Lima splits
// the value into words with shellwords, so this does too.
func checkQEMU(arch string) error {
	if arch == "" {
		return fmt.Errorf("rdd does not support QEMU on %s", goruntime.GOARCH)
	}
	// QEMU names some emulators differently from Lima's arch names.
	switch arch {
	case "armv7l":
		arch = "arm"
	case "ppc64le":
		arch = "ppc64"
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
	_, err = exec.LookPath(exe)
	return err
}
