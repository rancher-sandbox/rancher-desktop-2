// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package limavm

import (
	"context"
	"errors"
	"fmt"

	"github.com/lima-vm/lima/v2/pkg/driverutil"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limayaml"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/apis/lima/v1alpha1"
	"github.com/rancher-sandbox/rancher-desktop-daemon/pkg/hostinfo"
)

// validateLimaVMUniqueName validates that the LimaVM name is unique across all namespaces.
// This is critical because LimaVM names correspond to actual VM instances on the host system,
// which must be unique.
func validateLimaVMUniqueName(ctx context.Context, c client.Client, limavm *v1alpha1.LimaVM) error {
	// List all LimaVMs across all namespaces
	limavmList := &v1alpha1.LimaVMList{}
	if err := c.List(ctx, limavmList, &client.ListOptions{}); err != nil {
		return fmt.Errorf("failed to list LimaVMs for uniqueness check: %w", err)
	}

	// Check for name conflicts across all namespaces
	for _, existingVM := range limavmList.Items {
		// Skip if it's the same resource (UPDATE operation)
		if existingVM.UID == limavm.UID {
			continue
		}

		// Check if another instance with the same name exists
		if existingVM.Name == limavm.Name {
			return fmt.Errorf("LimaVM name %q is already used in namespace %q; LimaVM names must be unique across all namespaces",
				limavm.Name, existingVM.Namespace)
		}
	}

	return nil
}

// validateLimaVM validates a complete LimaVM object and returns warnings.
// Template validation is now handled by the ConfigMap admission webhook,
// so we only validate LimaVM-specific concerns here (like cross-namespace name uniqueness).
func validateLimaVM(ctx context.Context, c client.Client, limavm *v1alpha1.LimaVM) ([]string, error) {
	if limavm == nil {
		return nil, errors.New("limavm object cannot be nil")
	}

	var warnings []string

	// Skip validation if the object is being deleted
	// During deletion, the controller removes finalizers and may have already deleted owned resources
	if !limavm.DeletionTimestamp.IsZero() {
		return warnings, nil
	}

	if err := validateLimaVMUniqueName(ctx, c, limavm); err != nil {
		return warnings, err
	}

	return warnings, nil
}

// loadTemplateData loads and validates the template data map from a ConfigMap.
func loadTemplateData(ctx context.Context, data map[string]string) (*limatype.LimaYAML, error) {
	templateData, exists := data[v1alpha1.TemplateConfigMapKey]
	if !exists {
		return nil, fmt.Errorf("template ConfigMap must have a %q data entry", v1alpha1.TemplateConfigMapKey)
	}
	if templateData == "" {
		return nil, fmt.Errorf("%q data cannot be empty", v1alpha1.TemplateConfigMapKey)
	}

	// Call the Lima validator
	y, err := limayaml.Load(ctx, []byte(templateData), "")
	if err != nil {
		return nil, fmt.Errorf("failed to parse template: %w", err)
	}
	// Lima's callers set an unset vmType to Lima's default before they
	// validate a template, and Validate dereferences vmType for a Windows
	// guest, so this code does the same. It leaves a set vmType alone. For a
	// name that isn't built in, ResolveVMType scans for Lima drivers and can
	// write Lima's driver map without a lock while other admission requests
	// run. This code resolves a copy, because checkTemplateHostTypes must
	// still see whether the template itself sets vmType.
	validated := y
	if y.VMType == nil {
		resolved := *y
		if err := driverutil.ResolveVMType(&resolved); err != nil {
			return nil, fmt.Errorf("failed to validate template: %w", err)
		}
		validated = &resolved
	}
	// Second parameter controls whether to log warnings via logrus.Warn
	if err := limayaml.Validate(validated, false); err != nil {
		return nil, fmt.Errorf("failed to validate template: %w", err)
	}

	return y, nil
}

// checkTemplateHostTypes rejects a template when the host can't run its VM
// type, its arch or its mount type. Lima would report these only once the
// LimaVM exists. On an update, it skips a check when the update leaves that
// check's fields alone.
func checkTemplateHostTypes(types func() []hostinfo.VMType, y, old *limatype.LimaYAML) error {
	// Skipping these checks keeps a template editable, and its finalizer
	// removable, after the host loses its VM type, say when the user
	// uninstalls QEMU. The App webhook's ValidateUpdate skips the same
	// checks. If this function rechecked an unchanged field, it would deny
	// the App controller's patch of an accepted App change. limayaml.Load
	// always sets Arch.
	checkType := old == nil || !ptr.Equal(y.VMType, old.VMType) || !ptr.Equal(y.Arch, old.Arch)
	checkMount := checkType || !ptr.Equal(y.MountType, old.MountType)
	if !checkMount {
		return nil
	}
	setsVMType := y.VMType != nil
	if !setsVMType {
		// Lima's default for the template's arch is always a built-in driver.
		if err := driverutil.ResolveVMType(y); err != nil {
			return fmt.Errorf("failed to validate template: %w", err)
		}
	}
	if checkType {
		// hostinfo's list has only the drivers built into rdd, so this also
		// rejects a template that names an external driver.
		if err := hostinfo.CheckVMType(types(), *y.VMType); err != nil {
			if setsVMType {
				return fmt.Errorf("failed to validate template: vmType %w", err)
			}
			return fmt.Errorf("failed to validate template: the template doesn't set vmType, and Lima's default %w", err)
		}
		if err := hostinfo.CheckGuestArch(*y.VMType, *y.Arch); err != nil {
			return fmt.Errorf("failed to validate template: vmType %w", err)
		}
	}
	if err := hostinfo.CheckMountType(*y.VMType, ptr.Deref(y.MountType, "")); err != nil {
		return fmt.Errorf("failed to validate template: mountType %w", err)
	}
	return nil
}
