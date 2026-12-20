// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

//go:build !linux

package utils

import (
	"io"
	"net"
	"syscall"
)

// KeepUrgentDataInline is a Control function for net.ListenConfig and
// net.Dialer. Only Linux needs it.
func KeepUrgentDataInline(_, _ string, _ syscall.RawConn) error {
	return nil
}

// copyStream copies src to dst until EOF.
func copyStream(dst, src net.Conn) error {
	_, err := io.Copy(dst, src)
	return err
}
