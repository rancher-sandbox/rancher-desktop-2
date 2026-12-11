// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	cerrdefs "github.com/containerd/errdefs"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	ctrl "sigs.k8s.io/controller-runtime"

	appv1alpha1 "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/app/v1alpha1"
	containersv1alpha1 "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/containers/v1alpha1"
)

// localVolumeDriver is the only volume driver we support; we intentionally do
// not attempt to list files when using remote drivers.
const localVolumeDriver = "local"

// volumeFileEntry describes a single file or directory as returned by the
// `/passthrough/engine/volumes/${volume}/files/${path}` endpoint.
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

// validVolumeMirrorName reports whether the path segment can name a Volume
// mirror.  Every backend derives that name via [api.MirrorName], which
// produces a valid Kubernetes object name, so the object-name rule is both
// the widest check that rejects a path traversal and the narrowest one that
// accepts every mirror.
func validVolumeMirrorName(name string) bool {
	return len(validation.IsDNS1123Subdomain(name)) == 0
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

// HandleVolumeFiles implements the volume-files endpoint to list the
// contents of a directory within a volume. It is at
// `/passthrough/engine/volumes/{volume}/files/{path}`.
func (r *EngineReconciler) HandleVolumeFiles(w http.ResponseWriter, req *http.Request) {
	log := ctrl.LoggerFrom(req.Context())
	if req.Method != http.MethodGet {
		log.V(5).Info("Invalid method", "method", req.Method)
		http.Error(w, "Invalid method", http.StatusMethodNotAllowed)
		return
	}

	volumeName, rest, found := strings.Cut(strings.TrimLeft(req.URL.Path, "/"), "/")
	if !validVolumeMirrorName(volumeName) {
		log.V(5).Info("Invalid volume name", "volume", volumeName)
		http.Error(w, "Invalid volume name", http.StatusBadRequest)
		return
	}

	const filesSegment = "files"
	filesPrefix, rawPath, _ := strings.Cut(rest, "/")
	if !found || filesPrefix != filesSegment {
		log.V(5).Info("Invalid path, expected .../files/...", "path", req.URL.Path)
		http.Error(w, "Invalid path, expected .../files/...", http.StatusBadRequest)
		return
	}

	segments, err := splitVolumePath(rawPath)
	if err != nil {
		log.V(5).Info("Invalid path segment", "path", rawPath, "error", err)
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}

	var v containersv1alpha1.Volume
	err = r.Client.Get(req.Context(), types.NamespacedName{
		Namespace: appv1alpha1.AppNamespace,
		Name:      volumeName,
	}, &v)
	if err != nil {
		switch {
		case apierrors.IsNotFound(err):
			log.V(5).Info("Volume not found", "volume", volumeName)
			http.Error(w, "Volume not found", http.StatusNotFound)
		default:
			log.V(5).Info("Failed to get volume", "volume", volumeName, "error", err)
			http.Error(w, "Failed to get volume", http.StatusInternalServerError)
		}
		return
	}

	if v.Status.Driver != localVolumeDriver {
		log.V(5).Info("Volume does not use the local driver",
			"volume", volumeName, "driver", v.Status.Driver)
		w.Header().Set("Content-Type", "application/json")
		data := map[string]string{"error": "UNSUPPORTED_DRIVER", "driver": v.Status.Driver}
		_ = json.NewEncoder(w).Encode(data)
		return
	}

	r.engineMu.Lock()
	engine := r.engine
	r.engineMu.Unlock()
	if engine == nil {
		log.V(5).Info("Engine watcher not running")
		http.Error(w, "Engine watcher not running", http.StatusServiceUnavailable)
		return
	}

	entries, err := engine.listVolumeFiles(req.Context(), &v.Status, strings.Join(segments, "/"))
	if err != nil {
		switch {
		case errors.Is(err, errVolumeFilesNotSupported):
			log.V(5).Info("Engine does not support volume files")
			http.Error(w, errVolumeFilesNotSupported.Error(), http.StatusNotImplemented)
		case errors.Is(err, errVolumeNotMounted):
			log.V(5).Info("Volume not mounted", "volume", volumeName)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "NOT_MOUNTED"})
		case cerrdefs.IsNotFound(err):
			log.V(5).Info("Path not found", "volume", volumeName, "path", rawPath)
			http.Error(w, "Path not found", http.StatusNotFound)
		case cerrdefs.IsInvalidArgument(err):
			log.V(5).Info("Invalid argument", "error", err)
			http.Error(w, "Invalid argument", http.StatusBadRequest)
		default:
			log.V(5).Info("Failed to list volume files", "error", err)
			http.Error(w, fmt.Sprintf("Failed to list volume files: %v", err),
				http.StatusInternalServerError)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{"items": entries}); err != nil {
		log.Error(err, "Failed to write volume files response")
	}
}
