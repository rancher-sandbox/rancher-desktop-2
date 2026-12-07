# Lima VM template for BATS tests. It boots the distro image embedded in rdd,
# as the App's template does, so no test downloads one.
#
# Usage in test files:
#   VM_TEMPLATE=$(vm_template)
# Supports RDD_VM_TYPE and RDD_MOUNT_TYPE on Unix (they expand to
# `vmType: <value>` and `mountType: <value>` when set).

vm_template() {
    if is_windows; then
        cat <<'YAML'
vmType: wsl2
images:
- location: embedded:///distro.tar.xz
mountType: wsl2
containerd:
  system: false
  user: false
YAML
    else
        cat <<YAML
images:
- location: embedded:///distro.raw.xz
${RDD_VM_TYPE:+vmType: ${RDD_VM_TYPE}}
${RDD_MOUNT_TYPE:+mountType: ${RDD_MOUNT_TYPE}}
containerd:
  system: false
  user: false
YAML
    fi
}

# builtin_vm_type prints the VM type that rdd uses on this platform when
# neither the App spec nor RDD_VM_TYPE sets one.
builtin_vm_type() {
    if is_windows; then
        echo wsl2
    elif is_macos; then
        echo vz
    else
        echo qemu
    fi
}

# builtin_mount_type prints the mount type that rdd uses for builtin_vm_type
# when neither the App spec nor RDD_MOUNT_TYPE sets one.
builtin_mount_type() {
    if is_windows; then
        echo wsl2
    elif is_macos; then
        echo virtiofs
    else
        echo 9p
    fi
}
