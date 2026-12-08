// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	mobyclient "github.com/moby/moby/client"

	containersv1alpha1 "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/containers/v1alpha1"
)

// volumeFilesHelperImage is the image used to list the contents of a volume.
// It must provide a POSIX-ish `ls` accepting `-lA --full-time
// --group-directories-first`, as busybox's does. The container never runs
// a long-lived process: it only executes `ls` once and exits.
const volumeFilesHelperImage = "docker.io/library/busybox@sha256:a46257e06c82ad85242d0d38077d0a52d9896389ca60a1a59d3463db586e5fa4"

// dockerVolumePrefix is the expected prefix for Docker volume mount points on
// the host.
const dockerVolumePrefix = "/var/lib/docker/volumes/"

// lsOutputPattern parses a single line of `ls -lA --full-time
// --group-directories-first` output, for example:
//
//	drwxr-xr-x    2 root     users          40 2024-01-02 03:04:05.000000000 +0000 subdir
//
// We only match directories, symlinks, and regular files.
var lsOutputPattern = regexp.MustCompile(
	`^(?P<permissions>[dl-][rwxstST-]{9})\s+` +
		`(?P<link_count>\d+)\s+` +
		`(?P<owner>\S+)\s+(?P<group>\S+)\s+` +
		`(?P<size>\d+)\s+` +
		`(?P<date>\d{4}-\d{2}-\d{2})\s+` +
		`(?P<time>\d{2}:\d{2}:\d{2})(?:\.\d+)?\s+` +
		`(?P<timezone>[+-]\d{4})\s+` +
		`(?P<name>.+)\s*$`,
)

// parseLsOutput parses the output of `ls -lA --full-time
// --group-directories-first <fullPath>` into the [volumeFileEntry] values,
// assuming they are relative to dirPath.
func parseLsOutput(output io.Reader, fullPath, dirPath string) ([]volumeFileEntry, error) {
	var entries []volumeFileEntry
	scanner := bufio.NewScanner(output)
	for scanner.Scan() {
		match := lsOutputPattern.FindStringSubmatch(scanner.Text())
		if match == nil {
			continue
		}
		groups := make(map[string]string, lsOutputPattern.NumSubexp())
		for i, name := range lsOutputPattern.SubexpNames() {
			if name != "" {
				groups[name] = match[i]
			}
		}
		name := groups["name"]
		// Symlinks are reported by `ls -l` as `name -> target`; keep the full
		// "name -> target" for display, but derive `path` (used for navigation)
		// from the symlink's own name only.
		linkName := name
		if strings.HasPrefix(groups["permissions"], "l") {
			if arrow := strings.Index(name, " -> "); arrow >= 0 {
				linkName = name[:arrow]
			}
		}
		if linkName == fullPath {
			// The file name is the (whole) dir path: we listed a file.
			return nil, cerrdefs.ErrInvalidArgument.
				WithMessage(fmt.Sprintf("%q is not a directory", dirPath))
		}
		isDirectory := strings.HasPrefix(groups["permissions"], "d")
		size, _ := strconv.ParseInt(groups["size"], 10, 64)
		modified, err := time.Parse("2006-01-02 15:04:05 -0700",
			groups["date"]+" "+groups["time"]+" "+groups["timezone"])

		entry := volumeFileEntry{
			Name:        name,
			Path:        path.Join(dirPath, linkName),
			IsDirectory: isDirectory,
			Permissions: groups["permissions"],
			Owner:       groups["owner"],
			Group:       groups["group"],
		}
		if !isDirectory {
			entry.Size = size
		}
		if err == nil {
			entry.Modified = modified.Format(time.RFC3339)
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// ensureVolumeFilesHelperImage pulls [volumeFilesHelperImage] if it is not
// already present.
func (w *dockerWatcher) ensureVolumeFilesHelperImage(ctx context.Context) error {
	_, err := w.cli.ImageInspect(ctx, volumeFilesHelperImage)
	if err == nil {
		return nil
	}
	if !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("failed to inspect helper image: %w", err)
	}

	stream, err := w.cli.ImagePull(ctx, volumeFilesHelperImage, mobyclient.ImagePullOptions{})
	if err != nil {
		return fmt.Errorf("failed to pull helper image: %w", err)
	}
	for msg, err := range stream.JSONMessages(ctx) {
		if err != nil {
			return fmt.Errorf("failed to pull helper image: %w", err)
		}
		if msg.Error != nil {
			return fmt.Errorf("failed to pull helper image: %s", msg.Error.Message)
		}
	}
	return nil
}

func (w *dockerWatcher) hasMountPoint(reader io.Reader, mountPoint string) (bool, error) {
	// See https://docs.kernel.org/filesystems/proc.html#proc-pid-mountinfo-information-about-mounts
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) >= 5 && fields[4] == mountPoint {
			return true, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	return false, nil
}

// listVolumeFiles lists the entries of a volume at the given host mount point,
// using the relative path given by dirPath.
func (w *dockerWatcher) listVolumeFiles(ctx context.Context, volume *containersv1alpha1.VolumeStatus, dirPath string) ([]volumeFileEntry, error) {
	hostMount := path.Clean(volume.MountPoint)
	dirPath = strings.TrimLeft(path.Clean(dirPath), "/")
	if !strings.HasPrefix(hostMount, dockerVolumePrefix) {
		return nil, cerrdefs.ErrInvalidArgument.
			WithMessage(fmt.Sprintf("host mount %q is not under expected prefix %q", hostMount, dockerVolumePrefix))
	}
	if err := w.ensureVolumeFilesHelperImage(ctx); err != nil {
		return nil, err
	}

	// separator is used to distinguish the output of /mountinfo from the output of ls.
	const separator = "\n==========================\n"
	const mountPoint = "/volume"
	containerPath := path.Join(mountPoint, dirPath)

	created, err := w.cli.ContainerCreate(ctx, mobyclient.ContainerCreateOptions{
		Config: &container.Config{
			Image: volumeFilesHelperImage,
			Env:   []string{"LANG=C.UTF-8", fmt.Sprintf("TARGET_PATH=%s", containerPath)},
			Cmd: []string{"sh", "-c", strings.Join([]string{
				"cat /host-mountinfo",
				fmt.Sprintf("echo '%s' ", separator),
				`ls -lA --full-time --group-directories-first "$TARGET_PATH"`,
			}, " ; ")},
		},
		HostConfig: &container.HostConfig{
			// Use a bind mount instead of a volume mount, so we don't accidentally
			// recreate deleted mounts.
			Mounts: []mount.Mount{
				{
					Type:     mount.TypeBind,
					Source:   hostMount,
					Target:   mountPoint,
					ReadOnly: true,
				},
				{
					Type:     mount.TypeBind,
					Source:   "/proc/thread-self/mountinfo",
					Target:   "/host-mountinfo",
					ReadOnly: true,
				},
			},
			AutoRemove: false,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create helper container: %w", err)
	}
	defer func() {
		_, _ = w.cli.ContainerRemove(context.WithoutCancel(ctx), created.ID,
			mobyclient.ContainerRemoveOptions{Force: true})
	}()

	waitResult := w.cli.ContainerWait(ctx, created.ID,
		mobyclient.ContainerWaitOptions{Condition: container.WaitConditionNextExit})

	if _, err := w.cli.ContainerStart(ctx, created.ID, mobyclient.ContainerStartOptions{}); err != nil {
		return nil, fmt.Errorf("failed to start helper container: %w", err)
	}

	var exitCode int64
	select {
	case result := <-waitResult.Result:
		exitCode = result.StatusCode
	case err := <-waitResult.Error:
		return nil, fmt.Errorf("failed to wait for helper container: %w", err)
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	logs, err := w.cli.ContainerLogs(ctx, created.ID, mobyclient.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read helper container output: %w", err)
	}
	defer logs.Close()

	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, logs); err != nil {
		return nil, fmt.Errorf("failed to demultiplex helper container output: %w", err)
	}

	if exitCode != 0 {
		message := strings.TrimSpace(stderr.String())
		if strings.Contains(message, "No such file or directory") {
			return nil, cerrdefs.ErrNotFound.WithMessage(message)
		}
		if message == "" {
			message = fmt.Sprintf("ls exited with status %d", exitCode)
		}
		return nil, cerrdefs.ErrUnknown.WithMessage(message)
	}

	chunks := bytes.SplitN(stdout.Bytes(), []byte(separator), 2)
	if len(chunks) < 2 {
		return nil, errors.New("failed to split output into mount info and ls output")
	}

	if volume.Options["type"] != "" || volume.Options["device"] != "" {
		// If a local volume has either type or device, it is a mount (e.g. NFS).
		// Check if the volume is actually mounted on the host.
		hasMount, err := w.hasMountPoint(bytes.NewReader(chunks[0]), volume.MountPoint)
		if err != nil {
			return nil, fmt.Errorf("failed to check mount point: %w", err)
		}
		if !hasMount {
			return nil, errVolumeNotMounted
		}
	}

	return parseLsOutput(bytes.NewReader(chunks[1]), containerPath, dirPath)
}
