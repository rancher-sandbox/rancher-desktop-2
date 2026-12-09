# SPDX-License-Identifier: Apache-2.0
# SPDX-FileCopyrightText: SUSE LLC
# SPDX-FileCopyrightText: The Rancher Desktop Authors

load '../../helpers/load'

APP_NAME="app"

delete_app() {
    rdd ctl delete app "${APP_NAME}" --ignore-not-found
    rdd ctl wait --for=delete app/"${APP_NAME}" --timeout=30s 2>/dev/null || true
}

get_app_field() {
    rdd ctl get app "${APP_NAME}" -o jsonpath="{$1}"
}

local_setup_file() {
    setup_rdd_control_plane "app,rdd"
    delete_app
    rdd set --wait=false running=false
}

@test "HostInfo singleton is created at startup" {
    rdd ctl wait --for=create hostinfo/system --timeout=30s
}

@test "HostInfo has a positive cpu count" {
    run -0 rdd ctl get hostinfo system -o jsonpath='{.status.cpus}'
    assert_output_ge 1
}

@test "HostInfo has memory of at least 2 GiB" {
    run -0 rdd ctl get hostinfo system -o jsonpath='{.status.memory}'
    run -0 quantity_to_bytes "${output}"
    assert_output_ge $((2 * 1024 ** 3))
}

@test "HostInfo lists memory as a binary quantity" {
    run -0 rdd ctl get hostinfo system --no-headers
    assert_output --regexp '^system +[0-9]+ +[0-9]+(Ki|Mi|Gi|Ti) *$'
}

@test "rdd set --help lists virtualMachine properties" {
    run -0 rdd set --help
    assert_output --partial "virtualMachine.cpus"
    assert_output --partial "virtualMachine.memory"
    assert_output --partial "virtualMachine.vmType"
    assert_output --partial "virtualMachine.mountType"
}

@test "rdd set virtualMachine.cpus stores the value" {
    rdd set --wait=false virtualMachine.cpus=2

    run -0 get_app_field '.spec.virtualMachine.cpus'
    assert_output "2"
}

@test "rdd set virtualMachine.memory stores the value" {
    rdd set --wait=false virtualMachine.memory=4Gi

    run -0 get_app_field '.spec.virtualMachine.memory'
    assert_output "4Gi"
}

@test "rdd set preserves other fields when setting virtualMachine properties" {
    run -0 get_app_field '.spec.running'
    assert_output "false"
}

@test "webhook rejects memory below the 2 GiB minimum" {
    run -1 rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p='{"spec":{"virtualMachine":{"memory":"1Gi"}}}'
    assert_output --partial "denied the request"
    assert_output --partial "less than the minimum"
}

@test "webhook rejects cpus exceeding host count" {
    run -0 rdd ctl get hostinfo system -o jsonpath='{.status.cpus}'
    excessive=$((output + 1))

    run -1 rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p="{\"spec\":{\"virtualMachine\":{\"cpus\":${excessive}}}}"
    assert_output --partial "denied the request"
    assert_output --partial "exceeds the host CPU count"
}

@test "webhook rejects memory exceeding host total" {
    run -1 rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p='{"spec":{"virtualMachine":{"memory":"999999Gi"}}}'
    assert_output --partial "denied the request"
    assert_output --partial "exceeds the host memory"
}

@test "rdd set virtualMachine.cpus=0 is defaulted by the admission controller" {
    rdd set --wait=false virtualMachine.cpus=0

    run -0 get_app_field '.spec.virtualMachine.cpus'
    # The mutating webhook replaces the unset 0 with a concrete count.
    assert_output_ge 1
}

@test "webhook rejects a negative cpu count" {
    run -1 rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p='{"spec":{"virtualMachine":{"cpus":-1}}}'
    assert_output --partial "denied the request"
    assert_output --partial "must not be negative"
}

@test "rdd set virtualMachine.memory= is defaulted by the admission controller" {
    rdd set --wait=false "virtualMachine.memory="

    run -0 get_app_field '.spec.virtualMachine.memory'
    # The mutating webhook replaces the cleared memory with a concrete default
    # (RD1 settings), so it must not fall back to Lima's own default of empty.
    assert_output
}

@test "webhook accepts valid cpus and memory" {
    rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p='{"spec":{"virtualMachine":{"cpus":1,"memory":"2Gi"}}}'
}

@test "webhook accepts cpus=0 and defaults it" {
    rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p='{"spec":{"virtualMachine":{"cpus":0}}}'
}

@test "the App takes its VM type from RDD_VM_TYPE" {
    # In CI, unless a manual run sets RDD_VM_TYPE, this test checks that the field stays empty.
    run -0 get_app_field '.spec.virtualMachine.vmType'
    assert_output "${RDD_VM_TYPE:-}"
}

@test "the App takes its mount type from RDD_MOUNT_TYPE" {
    # In CI, unless a manual run sets RDD_MOUNT_TYPE, this test checks that the field stays empty.
    run -0 get_app_field '.spec.virtualMachine.mountType'
    assert_output "${RDD_MOUNT_TYPE:-}"
}

@test "webhook accepts the platform's default VM type and mount type" {
    # Set the mount type too. RDD_MOUNT_TYPE may have set a mount type, and
    # the built-in VM type may not accept it. Clearing it would not help,
    # because the defaulter runs on update too and fills it from
    # RDD_MOUNT_TYPE again.
    rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p="{\"spec\":{\"virtualMachine\":{\"vmType\":\"$(builtin_vm_type)\",\"mountType\":\"$(builtin_mount_type)\"}}}"
}

@test "webhook rejects a mount type that the VM type does not accept" {
    # Leave vmType alone, so the webhook checks only the mount type.
    vm_type=${RDD_VM_TYPE:-$(builtin_vm_type)}
    case ${vm_type} in
    qemu) rejected=wsl2 ;;
    *) rejected=9p ;;
    esac

    run -1 rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p="{\"spec\":{\"virtualMachine\":{\"mountType\":\"${rejected}\"}}}"
    assert_output --partial "denied the request"
    assert_output --partial "spec.virtualMachine.mountType \"${rejected}\" is not supported by vmType \"${vm_type}\""
}

@test "webhook rejects a VM type that the host does not offer" {
    # wsl2 exists only on Windows, and vz only on macOS.
    unsupported=wsl2
    is_windows && unsupported=vz

    run -1 rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p="{\"spec\":{\"virtualMachine\":{\"vmType\":\"${unsupported}\"}}}"
    assert_output --partial "denied the request"
    assert_output --partial "is not supported on this host"
}

@test "the CRD schema rejects an unknown VM type" {
    run -1 rdd ctl patch app "${APP_NAME}" \
        --type='merge' --dry-run=server \
        -p='{"spec":{"virtualMachine":{"vmType":"bogus"}}}'
    assert_output --partial "Unsupported value"
}
