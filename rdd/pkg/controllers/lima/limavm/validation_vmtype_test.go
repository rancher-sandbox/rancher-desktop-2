// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package limavm

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/lima-vm/lima/v2/pkg/limatype"
	"gotest.tools/v3/assert"

	corev1 "k8s.io/api/core/v1"

	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/lima/v1alpha1"
	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/hostinfo"
)

// hostCheckValidator returns a ConfigMapValidator whose host offers only the given VM types.
func hostCheckValidator(types ...hostinfo.VMType) *ConfigMapValidator {
	return &ConfigMapValidator{detectVMTypes: func() []hostinfo.VMType { return types }}
}

// templateConfigMap returns a template ConfigMap with the given YAML lines
// in front of a minimal valid template.
func templateConfigMap(lines string) *corev1.ConfigMap {
	return &corev1.ConfigMap{Data: map[string]string{
		v1alpha1.TemplateConfigMapKey: lines + "\nimages: [{location: \"https://example.com/image.qcow2\"}]\n",
	}}
}

// nonNativeArch returns a Lima arch that is not the host's.
func nonNativeArch() string {
	if runtime.GOARCH == "amd64" {
		return limatype.AARCH64
	}
	return limatype.X8664
}

func TestConfigMapValidator_ValidateCreate_HostCheck(t *testing.T) {
	// The tests in this file don't call t.Parallel, because Lima's
	// limayaml.Load replaces go-logging's global backend without a lock, and
	// go test -race reports parallel loads as a data race.
	v := hostCheckValidator(
		hostinfo.VMType{Name: "vz", Available: true},
		hostinfo.VMType{Name: "qemu", Reason: "QEMU not found"},
	)
	// The host offers only krunkit, so Lima's default type is not supported.
	krunkitOnly := hostCheckValidator(hostinfo.VMType{Name: "krunkit", Available: true})
	// The host offers Lima's default type for the host's arch.
	limaDefault := hostCheckValidator(hostinfo.VMType{Name: limatype.DefaultDriver(), Available: true})
	arch := nonNativeArch()

	tests := []struct {
		name      string
		validator *ConfigMapValidator
		template  string
		wantErr   string
	}{
		{name: "available type is accepted", validator: v, template: "vmType: vz"},
		{
			name:      "unavailable type is rejected with the reason",
			validator: v,
			template:  "vmType: qemu",
			wantErr:   `failed to validate template: vmType "qemu" is not available on this host: QEMU not found`,
		},
		{
			name:      "type the host does not offer is rejected",
			validator: v,
			template:  "vmType: wsl2",
			wantErr:   `failed to validate template: vmType "wsl2" is not supported on this host; supported VM types: vz, qemu`,
		},
		{
			name:      "type not built into rdd, such as an external driver, is rejected",
			validator: v,
			template:  "vmType: bogus",
			wantErr:   `failed to validate template: vmType "bogus" is not supported on this host`,
		},
		{
			name:      "krunkit missing from the host's list is rejected",
			validator: v,
			template:  "vmType: krunkit",
			wantErr:   `failed to validate template: vmType "krunkit" is not supported on this host`,
		},
		{
			name:      "unset type is checked as Lima's default",
			validator: krunkitOnly,
			template:  "",
			wantErr: fmt.Sprintf(`failed to validate template: the template doesn't set vmType, and Lima's default %q is not supported on this host`,
				limatype.DefaultDriver()),
		},
		{name: "unset type resolves to Lima's default", validator: limaDefault, template: ""},
		{
			name:      "vz rejects a non-native arch",
			validator: v,
			template:  "vmType: vz\narch: " + arch,
			wantErr:   fmt.Sprintf(`failed to validate template: vmType "vz" cannot run arch %q on this host`, arch),
		},
		{
			name:      "krunkit rejects a non-native arch",
			validator: krunkitOnly,
			template:  "vmType: krunkit\narch: " + arch,
			wantErr:   fmt.Sprintf(`failed to validate template: vmType "krunkit" cannot run arch %q on this host`, arch),
		},
		{
			name:      "wsl2 rejects a non-native arch",
			validator: hostCheckValidator(hostinfo.VMType{Name: "wsl2", Available: true}),
			template:  "vmType: wsl2\narch: " + arch,
			wantErr:   fmt.Sprintf(`failed to validate template: vmType "wsl2" cannot run arch %q on this host`, arch),
		},
		{
			name:      "mount type the VM type does not accept is rejected",
			validator: v,
			template:  "vmType: vz\nmountType: 9p",
			wantErr:   `failed to validate template: mountType "9p" is not supported by vmType "vz"; supported mount types: virtiofs, reverse-sshfs`,
		},
		{name: "mount type the VM type accepts is accepted", validator: v, template: "vmType: vz\nmountType: virtiofs"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.validator.ValidateCreate(context.Background(), templateConfigMap(tc.template))
			if tc.wantErr == "" {
				assert.NilError(t, err)
				return
			}
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestConfigMapValidator_ValidateCreate_QEMUArch tests that qemu needs the
// emulator for the template's arch. It sets $QEMU_SYSTEM_<ARCH>, so it can't
// run in parallel.
func TestConfigMapValidator_ValidateCreate_QEMUArch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rdd doesn't offer qemu on Windows, and shellwords would read the backslashes in the test binary's path as escapes")
	}
	v := hostCheckValidator(hostinfo.VMType{Name: "qemu", Available: true})
	arch := nonNativeArch()
	cm := templateConfigMap("vmType: qemu\narch: " + arch)
	env := "QEMU_SYSTEM_" + strings.ToUpper(arch)

	exe, err := os.Executable()
	assert.NilError(t, err)
	t.Setenv(env, exe)
	_, err = v.ValidateCreate(context.Background(), cm)
	assert.NilError(t, err, "the emulator for the template's arch is found")

	t.Setenv(env, "/nonexistent/qemu-system")
	_, err = v.ValidateCreate(context.Background(), cm)
	assert.ErrorContains(t, err, fmt.Sprintf(`vmType "qemu" cannot run arch %q on this host`, arch),
		"a missing emulator for the template's arch is rejected")
}

// TestConfigMapValidator_ValidateUpdate_HostCheck tests that an update checks
// the VM type and arch only when the template's vmType or arch changes, and
// the mount type only when vmType, arch or mountType changes.
func TestConfigMapValidator_ValidateUpdate_HostCheck(t *testing.T) {
	v := hostCheckValidator(
		hostinfo.VMType{Name: "vz", Available: true},
		hostinfo.VMType{Name: "qemu", Reason: "QEMU not found"},
	)
	ctx := context.Background()

	_, err := v.ValidateUpdate(ctx, templateConfigMap("vmType: qemu\ncpus: 2"), templateConfigMap("vmType: qemu\ncpus: 4"))
	assert.NilError(t, err, "an unchanged VM type is not checked")

	_, err = v.ValidateUpdate(ctx, templateConfigMap("vmType: vz"), templateConfigMap("vmType: qemu"))
	assert.ErrorContains(t, err, `vmType "qemu" is not available on this host`, "a changed VM type is checked")

	_, err = v.ValidateUpdate(ctx, templateConfigMap("vmType: vz"), templateConfigMap("vmType: vz\nmountType: 9p"))
	assert.ErrorContains(t, err, `mountType "9p" is not supported by vmType "vz"`, "a changed mount type is checked")

	_, err = v.ValidateUpdate(ctx, templateConfigMap("vmType: qemu\nmountType: 9p"), templateConfigMap("vmType: qemu\nmountType: reverse-sshfs"))
	assert.NilError(t, err, "an unchanged VM type is not checked when the mount type changes")

	_, err = v.ValidateUpdate(ctx, templateConfigMap("vmType: vz\nmountType: 9p\ncpus: 2"), templateConfigMap("vmType: vz\nmountType: 9p\ncpus: 4"))
	assert.NilError(t, err, "an unchanged mount type is not checked")

	_, err = v.ValidateUpdate(ctx, &corev1.ConfigMap{}, templateConfigMap("vmType: qemu"))
	assert.ErrorContains(t, err, `vmType "qemu" is not available on this host`, "the check runs when the old template does not load")

	_, err = v.ValidateUpdate(ctx, templateConfigMap("vmType: bogus\ncpus: 2"), templateConfigMap("vmType: bogus\ncpus: 4"))
	assert.NilError(t, err, "an unchanged VM type that the host doesn't offer is not checked")

	_, err = v.ValidateUpdate(ctx, templateConfigMap("cpus: 2"), templateConfigMap("vmType: \"\"\ncpus: 2"))
	assert.ErrorContains(t, err, `vmType "" is not supported on this host`, "an empty vmType is a change from an unset one")

	// Lima's default for a non-native arch is qemu, which this host can't run.
	arch := nonNativeArch()
	_, err = v.ValidateUpdate(ctx, templateConfigMap("cpus: 2"), templateConfigMap("arch: "+arch+"\ncpus: 2"))
	assert.ErrorContains(t, err, `Lima's default "qemu" is not available on this host`, "a changed arch is checked")

	_, err = v.ValidateUpdate(ctx, templateConfigMap("vmType: vz"), templateConfigMap("vmType: vz\narch: "+arch))
	assert.ErrorContains(t, err, fmt.Sprintf(`vmType "vz" cannot run arch %q on this host`, arch), "a changed arch is checked against the VM type")
}
