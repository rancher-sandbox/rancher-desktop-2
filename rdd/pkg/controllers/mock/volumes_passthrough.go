// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package mock

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"

	mobyvolume "github.com/moby/moby/api/types/volume"

	ctrl "sigs.k8s.io/controller-runtime"
)

// mockFileEntry describes a single file or directory within a mocked volume,
// as read from the static test data.
type mockFileEntry struct {
	volumeFileEntry
	Children []mockFileEntry `json:"children,omitempty"`
}

// volumeFileEntry describes a single file or directory as returned by the
// `/passthrough/mock/volumes/${volume}/files/${path}` endpoint.
type volumeFileEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsDirectory bool   `json:"isDirectory"`
	Size        int64  `json:"size"`
	Modified    string `json:"modified"`
	Permissions string `json:"permissions"`
	Owner       string `json:"owner"`
	Group       string `json:"group"`
}

type volumeWithFiles struct {
	mobyvolume.Volume
	Files []mockFileEntry `json:"Files"`
}

var (
	// volumeFiles holds the static volume info, keyed by the sanitized Kubernetes
	// object name (i.e. `.metadata.name`) of the volume.
	volumeFiles map[string]volumeWithFiles
	// volumeFilesMu protects access to volumeFiles.
	volumeFilesMu sync.Mutex
)

// loadVolumeFiles parses the static test data to extract the file trees for
// each volume, keyed by the volume's sanitized Kubernetes object name.
func loadVolumeFiles(data []byte) (map[string]volumeWithFiles, error) {
	var volumes []volumeWithFiles
	if err := json.Unmarshal(data, &volumes); err != nil {
		return nil, fmt.Errorf("failed to unmarshal static volume file data: %w", err)
	}
	result := make(map[string]volumeWithFiles, len(volumes))
	for _, volume := range volumes {
		result[sanitizeKubernetesObjectName(volume.Name)] = volume
	}
	return result, nil
}

// handleVolumeFiles is the handler for the
// `/passthrough/mock/volumes/{volume}/files/{path}` endpoint.  It returns a
// JSON array listing the contents of the given directory within the volume.
func (c *controller) handleVolumeFiles(w http.ResponseWriter, r *http.Request) {
	log := ctrl.LoggerFrom(r.Context())

	volumeFilesMu.Lock()
	if volumeFiles == nil {
		var err error
		volumeFiles, err = loadVolumeFiles(testVolumes)
		if err != nil {
			volumeFilesMu.Unlock()
			log.Error(err, "Failed to load static volume files")
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
	}
	volumeFilesMu.Unlock()

	volumeName, rest, found := strings.Cut(strings.TrimLeft(r.URL.Path, "/"), "/")
	if volumeName == "" {
		log.V(5).Info("Missing volume name")
		http.Error(w, "Missing volume name", http.StatusBadRequest)
		return
	}

	const filesSegment = "files"
	filesPrefix, rawPath, _ := strings.Cut(rest, "/")
	if !found || filesPrefix != filesSegment {
		log.V(5).Info("Invalid path, expected .../files/...", "path", r.URL.Path)
		http.Error(w, "Invalid path, expected .../files/...", http.StatusBadRequest)
		return
	}

	files, ok := volumeFiles[volumeName]
	if !ok {
		log.V(5).Info("Volume not found", "volume", volumeName)
		http.Error(w, "Volume not found", http.StatusNotFound)
		return
	}

	if files.Driver != "local" {
		log.V(5).Info("Unsupported volume driver", "volume", volumeName, "driver", files.Driver)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).
			Encode(map[string]any{"error": "UNSUPPORTED_DRIVER", "driver": files.Driver})
		return
	}

	segments, err := splitVolumePath(rawPath)
	if err != nil {
		log.V(5).Info("Invalid path segment", "path", rawPath, "error", err)
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}

	dirPath := ""
	entries := files.Files
	for _, segment := range segments {
		var next *mockFileEntry
		for i := range entries {
			if entries[i].Name == segment {
				next = &entries[i]
				break
			}
		}
		if next == nil || !next.IsDirectory {
			log.V(5).Info("Path not found", "volume", volumeName, "path", rawPath)
			http.Error(w, "Path not found", http.StatusNotFound)
			return
		}
		dirPath = path.Join(dirPath, segment)
		entries = next.Children
	}

	result := make([]volumeFileEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Path == "" {
			entry.Path = path.Join(dirPath, entry.Name)
		}
		result = append(result, entry.volumeFileEntry)
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"items": result}); err != nil {
		log.Error(err, "Failed to write volume files response")
	}
}

// splitVolumePath splits a `/`-separated, URL-escaped path into its segments,
// rejecting empty segments and `.`/`..` traversal attempts.  An empty input
// results in no segments (i.e. the volume root).
func splitVolumePath(rawPath string) ([]string, error) {
	segments := slices.DeleteFunc(strings.Split(path.Clean(strings.TrimLeft(rawPath, "/")), "/"),
		func(segment string) bool { return segment == "" || segment == "." })
	if slices.Contains(segments, "..") {
		return nil, fmt.Errorf("invalid path %q", rawPath)
	}
	return segments, nil
}
