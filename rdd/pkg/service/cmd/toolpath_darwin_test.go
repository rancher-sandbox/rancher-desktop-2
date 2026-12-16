// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package service

import (
	"testing"

	"gotest.tools/v3/assert"
)

func TestAppendDirs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, appendDirs("/usr/bin:/bin", "/opt/homebrew/bin", "/usr/local/bin"),
		"/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin")
	assert.Equal(t, appendDirs("/usr/local/bin:/usr/bin", "/opt/homebrew/bin", "/usr/local/bin"),
		"/usr/local/bin:/usr/bin:/opt/homebrew/bin", "a directory that is listed keeps its place")
	assert.Equal(t, appendDirs("", "/opt/homebrew/bin"), "/opt/homebrew/bin")
}
