// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package service

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// addToolDirsToPath appends the directories where Homebrew installs QEMU and
// krunkit to PATH. Started from Finder, the app gets only the system PATH. The
// service inherits that PATH from the app, and the Lima host agents inherit it
// from the service. Without these directories, rdd and Lima cannot find QEMU or
// krunkit. They go last so that a tool in a system directory is still found
// first.
func addToolDirsToPath() {
	_ = os.Setenv("PATH", appendDirs(os.Getenv("PATH"), "/opt/homebrew/bin", "/usr/local/bin"))
}

// appendDirs returns path with each of dirs added at the end, unless path
// already lists it.
func appendDirs(path string, dirs ...string) string {
	entries := filepath.SplitList(path)
	for _, dir := range dirs {
		if !slices.Contains(entries, dir) {
			entries = append(entries, dir)
		}
	}
	return strings.Join(entries, string(os.PathListSeparator))
}
