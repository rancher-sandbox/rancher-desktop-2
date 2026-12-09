// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package main

import (
	"archive/tar"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ulikunitz/xz"
	"gotest.tools/v3/assert"
)

type tarEntry struct {
	name     string
	typeflag byte
	mode     int64
	content  string
}

// tarXZ builds a data.tar.xz holding entries.
func tarXZ(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	zw, err := xz.NewWriter(&out)
	assert.NilError(t, err)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		header := &tar.Header{Name: e.name, Typeflag: e.typeflag, Mode: e.mode, Size: int64(len(e.content))}
		if e.typeflag == tar.TypeSymlink {
			header.Linkname = "dockerd"
			header.Size = 0
		}
		assert.NilError(t, tw.WriteHeader(header))
		_, err := tw.Write([]byte(e.content))
		assert.NilError(t, err)
	}
	assert.NilError(t, tw.Close())
	assert.NilError(t, zw.Close())
	return out.Bytes()
}

// arArchive builds a deb from name and content pairs, padding members as ar does.
func arArchive(members ...[2]string) []byte {
	var out bytes.Buffer
	out.WriteString(arMagic)
	for _, m := range members {
		fmt.Fprintf(&out, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", m[0], 0, 0, 0, "100644", len(m[1]))
		out.WriteString(m[1])
		if len(m[1])%2 == 1 {
			out.WriteString("\n")
		}
	}
	return out.Bytes()
}

func writeDeb(t *testing.T, content []byte) string {
	t.Helper()
	deb := filepath.Join(t.TempDir(), "test.deb")
	assert.NilError(t, os.WriteFile(deb, content, 0o644))
	return deb
}

func TestExtract(t *testing.T) {
	data := tarXZ(t, []tarEntry{
		{name: "./", typeflag: tar.TypeDir, mode: 0o755},
		{name: "./usr/bin/dockerd", typeflag: tar.TypeReg, mode: 0o755, content: "dockerd"},
		{name: "./usr/libexec/docker/docker-init", typeflag: tar.TypeReg, mode: 0o755, content: "init"},
		{name: "./usr/bin/link", typeflag: tar.TypeSymlink, mode: 0o777},
		{name: "./etc/default/docker", typeflag: tar.TypeReg, mode: 0o644, content: "unwanted"},
	})
	// An odd-length member before the data exercises ar's padding.
	deb := writeDeb(t, arArchive([2]string{"debian-binary", "2.0\n"}, [2]string{"control.tar.xz", "odd"}, [2]string{"data.tar.xz/", string(data)}))

	t.Run("extracts only the named members", func(t *testing.T) {
		dest := t.TempDir()
		assert.NilError(t, extract(deb, dest, []string{"usr/bin/dockerd", "usr/libexec/docker/docker-init"}))

		content, err := os.ReadFile(filepath.Join(dest, "usr", "bin", "dockerd"))
		assert.NilError(t, err)
		assert.Equal(t, string(content), "dockerd")
		content, err = os.ReadFile(filepath.Join(dest, "usr", "libexec", "docker", "docker-init"))
		assert.NilError(t, err)
		assert.Equal(t, string(content), "init")
		_, err = os.Stat(filepath.Join(dest, "etc"))
		assert.Assert(t, os.IsNotExist(err))
		if runtime.GOOS != "windows" {
			info, err := os.Stat(filepath.Join(dest, "usr", "bin", "dockerd"))
			assert.NilError(t, err)
			assert.Equal(t, info.Mode().Perm(), os.FileMode(0o755))
		}
	})

	t.Run("replaces a file from an earlier run", func(t *testing.T) {
		dest := t.TempDir()
		assert.NilError(t, extract(deb, dest, []string{"usr/bin/dockerd"}))
		assert.NilError(t, extract(deb, dest, []string{"usr/bin/dockerd"}))
	})

	t.Run("fails for a member the package lacks", func(t *testing.T) {
		err := extract(deb, t.TempDir(), []string{"usr/bin/dockerd", "usr/bin/missing"})
		assert.ErrorContains(t, err, "has no usr/bin/missing")
	})

	t.Run("fails for a member that is not a regular file", func(t *testing.T) {
		err := extract(deb, t.TempDir(), []string{"usr/bin/link"})
		assert.ErrorContains(t, err, "not a regular file")
	})

	t.Run("refuses a member outside the destination", func(t *testing.T) {
		for _, member := range []string{"../escape", "/etc/passwd"} {
			assert.ErrorContains(t, extract(deb, t.TempDir(), []string{member}), "relative path")
		}
	})
}

func TestExtractRejectsBadPackages(t *testing.T) {
	t.Run("not an ar archive", func(t *testing.T) {
		err := extract(writeDeb(t, []byte("plain text")), t.TempDir(), []string{"usr/bin/dockerd"})
		assert.ErrorContains(t, err, "not an ar archive")
	})

	t.Run("data archive with another compression", func(t *testing.T) {
		deb := writeDeb(t, arArchive([2]string{"debian-binary", "2.0\n"}, [2]string{"data.tar.zst", "zstd"}))
		err := extract(deb, t.TempDir(), []string{"usr/bin/dockerd"})
		assert.ErrorContains(t, err, "no data.tar.xz member (found debian-binary, data.tar.zst)")
	})
}
