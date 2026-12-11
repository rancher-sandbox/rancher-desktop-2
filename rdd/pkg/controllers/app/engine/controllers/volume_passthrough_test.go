// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"gotest.tools/v3/assert"

	appv1alpha1 "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/app/v1alpha1"
	containersv1alpha1 "github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/containers/v1alpha1"
)

// TestHandleVolumeFiles verifies the status-code mapping of
// [EngineReconciler.HandleVolumeFiles] for its invalid-input, volume-lookup,
// and engine-error branches, using a fake [engine] instead of a real or
// mock container engine.
func TestHandleVolumeFiles(t *testing.T) {
	localVolume := &containersv1alpha1.Volume{
		Name:      "my-volume",
		Namespace: appv1alpha1.AppNamespace,
		Status: containersv1alpha1.VolumeStatus{
			Name:   "my-volume",
			Driver: localVolumeDriver,
		},
	}
	remoteVolume := &containersv1alpha1.Volume{
		Name:      "remote-volume",
		Namespace: appv1alpha1.AppNamespace,
		Status: containersv1alpha1.VolumeStatus{
			Name:   "remote-volume",
			Driver: "nfs",
		},
	}

	tests := []struct {
		name       string
		urlPath    string
		noEngine   bool
		engine     *testEngine
		wantStatus int
		wantError  string
	}{
		{
			name:       "invalid volume name",
			urlPath:    "/../files/",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing files segment",
			urlPath:    "/my-volume/not-files/",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "path traversal",
			urlPath:    "/my-volume/files/../../etc",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown volume",
			urlPath:    "/no-such-volume/files/",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "non-local driver",
			urlPath:    "/remote-volume/files/",
			wantStatus: http.StatusOK,
			wantError:  "UNSUPPORTED_DRIVER",
		},
		{
			name:       "engine not running",
			urlPath:    "/my-volume/files/",
			noEngine:   true,
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:    "engine does not support volume files",
			urlPath: "/my-volume/files/",
			engine: &testEngine{
				listVolumeFilesErr: errVolumeFilesNotSupported,
			},
			wantStatus: http.StatusNotImplemented,
		},
		{
			name:    "path not found",
			urlPath: "/my-volume/files/missing",
			engine: &testEngine{
				listVolumeFilesErr: cerrdefs.ErrNotFound.WithMessage("not found"),
			},
			wantStatus: http.StatusNotFound,
		},
		{
			name:    "invalid argument",
			urlPath: "/my-volume/files/file.txt",
			engine: &testEngine{
				listVolumeFilesErr: cerrdefs.ErrInvalidArgument.WithMessage("not a directory"),
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:    "unknown engine error",
			urlPath: "/my-volume/files/",
			engine: &testEngine{
				listVolumeFilesErr: cerrdefs.ErrUnknown.WithMessage("boom"),
			},
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:    "success",
			urlPath: "/my-volume/files/",
			engine: &testEngine{
				listVolumeFilesEntries: []volumeFileEntry{
					{Name: "file.txt", Path: "/file.txt"},
				},
			},
			wantStatus: http.StatusOK,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := &EngineReconciler{
				Client: newEngineImagePullReconcilerTestClient(t, localVolume, remoteVolume),
			}
			if !test.noEngine {
				e := test.engine
				if e == nil {
					e = &testEngine{}
				}
				r.engine = e
			}

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, test.urlPath, http.NoBody)
			w := httptest.NewRecorder()
			r.HandleVolumeFiles(w, req)

			assert.Equal(t, w.Code, test.wantStatus)
			if test.wantError != "" {
				var result map[string]any
				assert.NilError(t, json.Unmarshal(w.Body.Bytes(), &result))
				assert.Equal(t, result["error"], test.wantError)
			}
		})
	}
}
