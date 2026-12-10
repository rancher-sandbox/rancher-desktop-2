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

// loadTemplateData loads and validates the template data map from a ConfigMap,
// and returns the loaded template.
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
	// run. It resolves a copy, because the host check must still see whether
	// the template itself sets vmType.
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

// checkTemplateHostTypes rejects a template when the host does not offer its
// VM type or cannot run it right now, when that VM type cannot run the
// template's arch on the host, or when the VM type does not accept the
// template's mount type. Lima reports these only once the LimaVM exists, when
// its driver prepares the instance. When old is not nil, it checks the VM type
// and arch only when the template's vmType or arch differs from old's, and
// the mount type only when vmType, arch or mountType differs.
func checkTemplateHostTypes(types func() []hostinfo.VMType, y, old *limatype.LimaYAML) error {
	// The App webhook's ValidateUpdate checks the VM type and the mount type
	// by the rule in the doc comment, and the App spec doesn't set an arch.
	// Keep this function's update rule no stricter than the App webhook's,
	// because the App controller copies an accepted App change into this
	// template with a patch. Say the host can no longer run the VM type, and
	// an App update changes only the mount type. The App webhook checks only
	// the mount type and accepts it. If this function also checked the VM
	// type, it would deny the patch, and the App could never apply the change.
	//
	// An update that leaves vmType, arch and mountType alone passes without a
	// check. So the patch that removes the template's finalizer still works
	// when the host can no longer run the VM type.
	//
	// An empty vmType counts as set, because the host check rejects an empty
	// vmType but gives an unset one Lima's default. Arch is never unset here,
	// because limayaml.Load fills it in.
	checkType := old == nil || !ptr.Equal(y.VMType, old.VMType) || !ptr.Equal(y.Arch, old.Arch)
	checkMount := checkType || !ptr.Equal(y.MountType, old.MountType)
	if !checkMount {
		return nil
	}
	setsVMType := y.VMType != nil
	if !setsVMType {
		// ResolveVMType sets Lima's default for the template's arch, which is
		// always a built-in driver. A template that names a type doesn't go
		// through ResolveVMType, because for a name that isn't built in, Lima's
		// driver lookup rescans the driver directories and can write its driver
		// map without a lock.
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
