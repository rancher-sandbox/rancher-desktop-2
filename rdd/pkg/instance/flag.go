// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package instance

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// ParseFlag handles the --instance flag before Cobra processes any flags. It
// sets RDD_INSTANCE from the flag and returns args with the flag removed. Only
// args[1] is examined, so a caller that accepts other flags before --instance
// must remove them first.
//
// Cobra's own flag parsing would come too late. This package caches instance
// names, suffixes and directories with sync.OnceValue on first access, and it
// may already be initialized by the time PersistentPreRun runs. After that, a
// change to RDD_INSTANCE does not take effect. Commands that set
// DisableFlagParsing:true, such as kubectl and ctl, also read os.Args
// directly, so --instance must be gone before they run. Otherwise kubectl
// would take --instance for the program name and fail with an unknown command
// error.
func ParseFlag(args []string) []string {
	if len(args) < 2 {
		return args
	}
	if after, ok := strings.CutPrefix(args[1], "--instance="); ok {
		if after != "" {
			_ = os.Setenv("RDD_INSTANCE", after)
		}
		return append(args[:1], args[2:]...)
	}
	if args[1] == "--instance" {
		if len(args) > 2 {
			value := args[2]
			if value != "" && !strings.HasPrefix(value, "-") {
				_ = os.Setenv("RDD_INSTANCE", value)
				return append(args[:1], args[3:]...)
			}
		}
		return append(args[:1], args[2:]...)
	}
	return args
}

// Command returns a command that runs the current executable with
// --instance=<this instance> before args, so the child serves the instance
// that this process resolved.
func Command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// os.Executable() returns the invoked path on macOS (symlinks included)
	// and for a copy anywhere. A child started from rdd-<instance> would then
	// take its instance from that name over the RDD_INSTANCE that it inherits,
	// but --instance outranks the name.
	//
	// On Linux, os.Executable() resolves symlinks. When rdd runs through a
	// symlink, the child runs under the name of the file that the symlink
	// points to, and fails unless that name is rdd, rdd-<instance> or one
	// that starts with "rdd." and a digit. Passing "rdd" as the child's
	// argv[0] would avoid this. But Lima's usrlocal package finds its
	// libexec and share directories from os.Args[0], and it resolves a bare
	// "rdd" through PATH, so it would look in the installation of whichever
	// rdd comes first on PATH before this one.
	return exec.CommandContext(ctx, exe, append([]string{"--instance=" + Suffix()}, args...)...), nil
}
