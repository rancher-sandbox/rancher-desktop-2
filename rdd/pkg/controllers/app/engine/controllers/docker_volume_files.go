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
// See [dockerWatcher.listVolumeFiles] for the commands required.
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
		`(?P<name>.+)$`, // The name may end with spaces.
)

// parseLsOutput parses the output of `ls -lA --full-time
// --group-directories-first <fullPath>` into the [volumeFileEntry] values,
// assuming they are relative to dirPath.
func parseLsOutput(output io.Reader, fullPath, dirPath string) ([]volumeFileEntry, error) {
	entries := []volumeFileEntry{} // Ensure the slice is not nil.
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
		// Note that we do not handle unusual file name encodings correctly here;
		// the display will be incorrect on errors.  We may fix that once we have a
		// VM-side agent that can emit correctly escaped names.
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

// hasMountPoint checks if the given mount point exists in the provided
// mountinfo reader.  It returns an error if the mountinfo is invalid.
func (w *dockerWatcher) hasMountPoint(reader io.Reader, mountPoint string) (bool, error) {
	// See https://docs.kernel.org/filesystems/proc.html#proc-pid-mountinfo-information-about-mounts
	hasRoot := false
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		fields := strings.Fields(line)
		if len(fields) >= 5 {
			switch fields[4] {
			case mountPoint:
				return true, nil
			case "/":
				hasRoot = true
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	if !hasRoot {
		return false, errors.New("failed to mount volume")
	}
	return false, nil
}

// listVolumeFiles lists the entries of a volume at the given host mount point,
// using the relative path given by dirPath.
func (w *dockerWatcher) listVolumeFiles(ctx context.Context, volume *containersv1alpha1.VolumeStatus, dirPath string) ([]volumeFileEntry, error) {
	hostMount := path.Clean(volume.MountPoint)
	dirPath = strings.TrimLeft(path.Clean(dirPath), "/")
	if !strings.HasPrefix(hostMount, dockerVolumePrefix) {
		// This is unexpected; in case this is a security issue, we fail early.
		// Given that the volume would be created by the user who has full control,
		// though, it is probably fine.
		return nil, fmt.Errorf("host mount %q is not under expected prefix %q", hostMount, dockerVolumePrefix)
	}
	if err := w.ensureVolumeFilesHelperImage(ctx); err != nil {
		return nil, err
	}

	const mountPoint = "/volume"
	containerPath := path.Join(mountPoint, dirPath)

	created, err := w.cli.ContainerCreate(ctx, mobyclient.ContainerCreateOptions{
		Config: &container.Config{
			Image:      volumeFilesHelperImage,
			Entrypoint: []string{"/bin/sh", "-c"},
			Env:        []string{fmt.Sprintf("TARGET_PATH=%s", containerPath)},
			Cmd: []string{`
				cat /proc/$(cat /docker.pid)/mountinfo
				printf '\x00'
				case $(readlink -f "$TARGET_PATH") in
				/volume|/volume/*) ls -lA --full-time --group-directories-first "$TARGET_PATH";;
				'') printf 'cannot access '%s': No such file or directory\n' "$TARGET_PATH" >&2; exit 1 ;;
				*) printf 'Invalid target path %s\n' "$TARGET_PATH" >&2; exit 1 ;;
				esac
			`},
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
					Source:   "/var/run/docker.pid",
					Target:   "/docker.pid",
					ReadOnly: true,
				},
			},
			AutoRemove: false,
			// Use the host's PID namespace to read dockerd's mountinfo.
			PidMode: "host",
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
		// Drain the wait, since we no longer care about it.
		go func() {
			select {
			case <-waitResult.Result:
			case err := <-waitResult.Error:
				_ = err // Silence linter.
			case <-ctx.Done():
			}
		}()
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

	// Use a pipe for stdout, so we don't need to hold it all in memory.
	stdout, stdoutWriter := io.Pipe()
	var stderr bytes.Buffer
	go func() {
		_, err := stdcopy.StdCopy(stdoutWriter, &stderr, logs)
		stdoutWriter.CloseWithError(err)
	}()
	defer stdout.Close()

	// getExitCodeFailure returns the appropriate error if the container exited
	// with a non-zero exit code; otherwise, it returns nil.
	getExitCodeFailure := func() error {
		if exitCode == 0 {
			return nil
		}
		// Drain stdout, so that stderr can be read completely without blocking.
		// This corrupts bufReader, but we never use it again.
		_, copyErr := io.Copy(io.Discard, stdout)
		message := strings.TrimSpace(stderr.String())
		if strings.Contains(message, "No such file or directory") {
			return cerrdefs.ErrNotFound.WithMessage(message)
		}
		if strings.HasPrefix(message, "Invalid target path") {
			return cerrdefs.ErrInvalidArgument.WithMessage(message)
		}
		if copyErr != nil {
			return cerrdefs.ErrUnknown.WithMessage(copyErr.Error())
		}
		if message == "" {
			message = fmt.Sprintf("ls exited with status %d", exitCode)
		}
		return cerrdefs.ErrUnknown.WithMessage(message)
	}

	// Check for mount information _before_ checking the exit code, so that we
	// report NOT_MOUNTED instead of `ls` failing.
	bufReader := bufio.NewReader(stdout)
	mountinfo, err := bufReader.ReadBytes('\x00')
	if err != nil {
		// We failed to read mount information; if that happened because of a
		// container-side failure, return that error instead.
		if exitCodeErr := getExitCodeFailure(); exitCodeErr != nil {
			return nil, exitCodeErr
		}
		return nil, fmt.Errorf("failed to read mount info: %w", err)
	}

	if volume.Options["type"] != "" || volume.Options["device"] != "" {
		mountinfo = bytes.TrimSuffix(mountinfo, []byte{'\x00'})
		// If a local volume has either type or device, it is a mount (e.g. NFS).
		// Check if the volume is actually mounted on the host.
		hasMount, err := w.hasMountPoint(bytes.NewReader(mountinfo), volume.MountPoint)
		if err != nil {
			return nil, fmt.Errorf("failed to check mount point: %w", err)
		}
		if !hasMount {
			return nil, errVolumeNotMounted
		}
	}

	if err := getExitCodeFailure(); err != nil {
		return nil, err
	}

	return parseLsOutput(bufReader, containerPath, dirPath)
}
