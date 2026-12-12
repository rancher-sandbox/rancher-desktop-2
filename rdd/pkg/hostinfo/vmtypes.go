// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package hostinfo

import (
	"fmt"
	goruntime "runtime"
	"slices"
	"strings"
)

// VM types that spec.virtualMachine.vmType accepts.
const (
	VMTypeVZ      = "vz"
	VMTypeQEMU    = "qemu"
	VMTypeKrunkit = "krunkit"
	VMTypeWSL2    = "wsl2"
)

// AllVMTypes returns every valid spec.virtualMachine.vmType value.
func AllVMTypes() []string {
	return []string{VMTypeVZ, VMTypeQEMU, VMTypeKrunkit, VMTypeWSL2}
}

// Mount types that spec.virtualMachine.mountType accepts.
const (
	MountTypeVirtiofs     = "virtiofs"
	MountType9p           = "9p"
	MountTypeReverseSSHFS = "reverse-sshfs"
	MountTypeWSL2         = "wsl2"
)

// AllMountTypes returns every valid spec.virtualMachine.mountType value.
func AllMountTypes() []string {
	return []string{MountTypeVirtiofs, MountType9p, MountTypeReverseSSHFS, MountTypeWSL2}
}

// DefaultVMType returns the VM type that rdd uses when the App spec leaves it
// unset: vz on macOS, wsl2 on Windows, and qemu elsewhere.
func DefaultVMType() string {
	switch goruntime.GOOS {
	case "darwin":
		return VMTypeVZ
	case "windows":
		return VMTypeWSL2
	default:
		return VMTypeQEMU
	}
}

// VMTypeOrDefault returns vmType, or DefaultVMType when vmType is empty.
func VMTypeOrDefault(vmType string) string {
	if vmType == "" {
		return DefaultVMType()
	}
	return vmType
}

// MountTypes lists the mount types that Lima accepts for vmType on this OS,
// with rdd's default first. It returns nil for a VM type without mount types.
func MountTypes(vmType string) []string {
	switch vmType {
	case VMTypeVZ, VMTypeKrunkit:
		return []string{MountTypeVirtiofs, MountTypeReverseSSHFS}
	case VMTypeQEMU:
		// Lima's QEMU driver supports virtiofs only on a Linux host, and
		// doesn't support 9p on a Windows host.
		switch goruntime.GOOS {
		case "linux":
			return []string{MountType9p, MountTypeReverseSSHFS, MountTypeVirtiofs}
		case "windows":
			return []string{MountTypeReverseSSHFS}
		}
		return []string{MountType9p, MountTypeReverseSSHFS}
	case VMTypeWSL2:
		return []string{MountTypeWSL2}
	}
	return nil
}

// CheckVMType returns nil when types lists vmType as available. Otherwise it
// returns an error whose text starts with the quoted type, for the caller to
// prefix with the name of the field that set it.
func CheckVMType(types []VMType, vmType string) error {
	for _, t := range types {
		if t.Name != vmType {
			continue
		}
		if !t.Available {
			return fmt.Errorf("%q is not available on this host: %s", vmType, t.Reason)
		}
		return nil
	}
	names := make([]string, len(types))
	for i, t := range types {
		names[i] = t.Name
	}
	return fmt.Errorf("%q is not supported on this host; supported VM types: %s",
		vmType, strings.Join(names, ", "))
}

// CheckGuestArch returns an error when vmType cannot run a guest of arch, a
// Lima arch name such as "x86_64", on this host. Lima's vz, krunkit and wsl2
// drivers run only the host's arch, and qemu needs the system emulator for
// arch. A guest of the host's arch passes, because CheckVMType already checks
// that the host can run vmType. The error text starts with the quoted VM type,
// for the caller to prefix with the name of the field that set it.
func CheckGuestArch(vmType, arch string) error {
	if arch == hostArch() {
		return nil
	}
	switch vmType {
	case VMTypeQEMU:
		if err := checkQEMU(arch); err != nil {
			return fmt.Errorf("%q cannot run arch %q on this host: %w", vmType, arch, err)
		}
	case VMTypeVZ, VMTypeKrunkit, VMTypeWSL2:
		return fmt.Errorf("%q cannot run arch %q on this host, only %q", vmType, arch, hostArch())
	}
	return nil
}

// hostArch returns the Lima arch name of the host, or "" for a host arch
// that rdd does not support.
func hostArch() string {
	return map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[goruntime.GOARCH]
}

// CheckMountType returns an error when vmType does not accept mountType. An
// empty mount type selects the VM type's default. The error text starts with
// the quoted mount type, for the caller to prefix with the name of the field
// that set it.
func CheckMountType(vmType, mountType string) error {
	if mountType == "" {
		return nil
	}
	accepted := MountTypes(vmType)
	if slices.Contains(accepted, mountType) {
		return nil
	}
	return fmt.Errorf("%q is not supported by vmType %q; supported mount types: %s",
		mountType, vmType, strings.Join(accepted, ", "))
}

// VMType describes one hypervisor that the host can offer.
type VMType struct {
	// Name is the value of spec.virtualMachine.vmType that selects it.
	Name string
	// Available is false when the host cannot run this type right now.
	Available bool
	// Reason says why the type is unavailable. It is empty when Available is
	// true.
	Reason string
}

// vmTypeIf reports a type as available when err is nil, and otherwise as
// unavailable for the reason that err gives.
func vmTypeIf(name string, err error) VMType {
	if err != nil {
		return VMType{Name: name, Reason: err.Error()}
	}
	return VMType{Name: name, Available: true}
}
