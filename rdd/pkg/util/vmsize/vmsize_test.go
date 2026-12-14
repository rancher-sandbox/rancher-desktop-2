// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package vmsize

import (
	"testing"

	"gotest.tools/v3/assert"

	"k8s.io/apimachinery/pkg/api/resource"
)

func TestMemoryBytes(t *testing.T) {
	tests := []struct {
		quantity string
		want     int64
	}{
		{"3Gi", 3 << 30},
		{"4G", 3815 << 20},
		{"1", 1 << 20},
	}
	for _, tt := range tests {
		t.Run(tt.quantity, func(t *testing.T) {
			assert.Equal(t, MemoryBytes(resource.MustParse(tt.quantity)), tt.want)
		})
	}
}
