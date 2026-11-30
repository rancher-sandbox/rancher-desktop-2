// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

//go:build !darwin

package service

// addToolDirsToPath leaves PATH alone outside macOS.
func addToolDirsToPath() {}
