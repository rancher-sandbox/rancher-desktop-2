// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"gotest.tools/v3/assert"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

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
		method     string
		urlPath    string
		noEngine   bool
		getErr     error
		engine     *testEngine
		wantStatus int
		wantError  string
	}{
		{
			name:       "invalid method",
			method:     http.MethodPost,
			urlPath:    "/my-volume/files/",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:       "volume lookup fails",
			urlPath:    "/my-volume/files/",
			getErr:     errors.New("boom"),
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:    "volume not mounted",
			urlPath: "/my-volume/files/",
			engine: &testEngine{
				listVolumeFilesErr: errVolumeNotMounted,
			},
			wantStatus: http.StatusOK,
			wantError:  "NOT_MOUNTED",
		},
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
					{Name: "file.txt", Path: "file.txt"},
				},
			},
			wantStatus: http.StatusOK,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := newEngineImagePullReconcilerTestClient(t, localVolume, remoteVolume)
			if test.getErr != nil {
				watchClient, ok := c.(client.WithWatch)
				assert.Assert(t, ok, "fake client does not implement client.WithWatch")
				c = interceptor.NewClient(watchClient, interceptor.Funcs{
					Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
						return test.getErr
					},
				})
			}
			r := &EngineReconciler{Client: c}
			if !test.noEngine {
				e := test.engine
				if e == nil {
					e = &testEngine{}
				}
				r.engine = e
			}

			method := test.method
			if method == "" {
				method = http.MethodGet
			}
			req := httptest.NewRequestWithContext(t.Context(), method, test.urlPath, http.NoBody)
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

// TestVolumeFileEntryZeroSize verifies that an empty file still reports its
// size on the wire; the page renders a missing size as "NaN undefined".
func TestVolumeFileEntryZeroSize(t *testing.T) {
	data, err := json.Marshal(volumeFileEntry{Name: "empty", Path: "empty", Size: 0})
	assert.NilError(t, err)

	var decoded map[string]any
	assert.NilError(t, json.Unmarshal(data, &decoded))
	size, ok := decoded["size"]
	assert.Assert(t, ok, "size key missing from %s", data)
	assert.Equal(t, size, float64(0))
}
