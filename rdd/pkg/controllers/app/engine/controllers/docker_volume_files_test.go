// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"bytes"
	"strings"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"gotest.tools/v3/assert"

	containersv1alpha1 "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/containers/v1alpha1"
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
			name:    "empty directory",
			output:  "total 0\n",
			dirPath: "",
			want:    []volumeFileEntry{},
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

// TestHasMountPoint verifies the mount detection on `mountinfo` text.  Field 5
// of each line is the mount point.
func TestHasMountPoint(t *testing.T) {
	const mountPoint = "/var/lib/docker/volumes/data/_data"
	tests := []struct {
		name      string
		mountinfo string
		want      bool
		wantErr   bool
	}{
		{
			name: "mounted",
			mountinfo: "22 1 8:1 / / rw - ext4 /dev/sda1 rw\n" +
				"40 22 0:35 / " + mountPoint + " rw - tmpfs none rw\n",
			want: true,
		},
		{
			name:      "not mounted",
			mountinfo: "22 1 8:1 / / rw - ext4 /dev/sda1 rw\n",
		},
		{
			name: "only a longer path",
			mountinfo: "22 1 8:1 / / rw - ext4 /dev/sda1 rw\n" +
				"40 22 0:35 / " + mountPoint + "/sub rw - tmpfs none rw\n",
		},
		{
			name:      "no root entry",
			mountinfo: "40 22 0:35 / /proc rw - proc none rw\n",
			wantErr:   true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := &dockerWatcher{}
			got, err := w.hasMountPoint(strings.NewReader(test.mountinfo), mountPoint)
			if test.wantErr {
				assert.ErrorContains(t, err, "failed to mount volume")
				return
			}
			assert.NilError(t, err)
			assert.Equal(t, got, test.want)
		})
	}
}

// TestListVolumeFilesRejectsForeignMount verifies that listVolumeFiles fails
// before it contacts the engine when the host mount is outside the Docker
// volume directory.  The watcher has no client, so an engine call would panic.
func TestListVolumeFilesRejectsForeignMount(t *testing.T) {
	w := &dockerWatcher{}
	volume := &containersv1alpha1.VolumeStatus{MountPoint: "/var/lib/docker/volumes/../../../etc"}
	_, err := w.listVolumeFiles(t.Context(), volume, "")
	assert.ErrorContains(t, err, "is not under expected prefix")
}
