// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"bytes"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"gotest.tools/v3/assert"
)

// TestParseLsOutput verifies that parseLsOutput correctly turns the output of
// `ls -lA --full-time --group-directories-first` into [volumeFileEntry]
// values, including the handling of symlinks (whose `ls -l` entry has the
// form `name -> target`).
func TestParseLsOutput(t *testing.T) {
	tests := []struct {
		name    string
		output  string
		dirPath string
		want    []volumeFileEntry
		err     error
	}{
		{
			name: "regular file and directory",
			output: "total 8\n" +
				"drwxr-xr-x    2 root     users          40 2024-01-02 03:04:05.000000000 +0000 subdir\n" +
				"-rw-r--r--    1 root     users         123 2024-01-02 03:04:05.000000000 +0000 file.txt\n",
			dirPath: "",
			want: []volumeFileEntry{
				{
					Name: "subdir", Path: "subdir", IsDirectory: true,
					Permissions: "drwxr-xr-x", Owner: "root", Group: "users",
					Modified: "2024-01-02T03:04:05Z",
				},
				{
					Name: "file.txt", Path: "file.txt", IsDirectory: false,
					Size: 123, Permissions: "-rw-r--r--", Owner: "root", Group: "users",
					Modified: "2024-01-02T03:04:05Z",
				},
			},
		},
		{
			name: "symlink name includes target for display, path does not",
			output: "total 4\n" +
				"lrwxrwxrwx    1 root     users          18 2024-01-02 03:04:05.000000000 +0000 current -> releases/v1.2.3\n",
			dirPath: "",
			want: []volumeFileEntry{
				{
					// Name is shown as `ls` would display it (including the
					// target), but Path (used for navigation) is based only
					// on the symlink's own name.
					Name: "current -> releases/v1.2.3", Path: "current", IsDirectory: false,
					Size: 18, Permissions: "lrwxrwxrwx", Owner: "root", Group: "users",
					Modified: "2024-01-02T03:04:05Z",
				},
			},
		},
		{
			name: "symlink within a subdirectory",
			output: "total 4\n" +
				"lrwxrwxrwx    1 root     users           6 2024-01-02 03:04:05.000000000 +0000 latest -> v1.2.3\n",
			dirPath: "releases",
			want: []volumeFileEntry{
				{
					Name: "latest -> v1.2.3", Path: "releases/latest", IsDirectory: false,
					Size: 6, Permissions: "lrwxrwxrwx", Owner: "root", Group: "users",
					Modified: "2024-01-02T03:04:05Z",
				},
			},
		},
		{
			name: "listing a file",
			output: "total 4\n" +
				"-rw-r--r--    1 root     users         123 2024-01-02 03:04:05.000000000 +0000 /volume/file.txt\n",
			dirPath: "file.txt",
			err:     cerrdefs.ErrInvalidArgument,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseLsOutput(bytes.NewBufferString(test.output), "/volume/"+test.dirPath, test.dirPath)
			if test.err != nil {
				assert.ErrorIs(t, err, test.err)
			} else {
				assert.NilError(t, err)
				assert.DeepEqual(t, got, test.want)
			}
		})
	}
}
