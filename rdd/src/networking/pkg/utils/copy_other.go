// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

//go:build !linux

package utils

import (
	"io"
	"net"
)

// copyStream copies src to dst until EOF.
func copyStream(dst, src net.Conn) error {
	_, err := io.Copy(dst, src)
	return err
}
