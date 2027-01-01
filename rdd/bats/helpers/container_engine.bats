# bats file_tags=opensuse

load 'load'

########################################################################

# The stubs report GUEST_ID as the engine ID in the App's VM, DOCKER_ID as the
# engine ID that `docker info` reports, and RUN_DOCKER_ID as the one that
# `rdd run docker info` reports. An empty GUEST_ID fails the read.
rdd() {
    if [[ "$*" == "run docker info --format {{.ID}}" ]]; then
        echo "${RUN_DOCKER_ID}"
        return
    fi
    [[ "$*" == "limavm shell rd sudo cat /var/lib/docker/engine-id" ]] || return 1
    [[ -n "${GUEST_ID}" ]] || return 1
    echo "${GUEST_ID}"
}

docker() {
    [[ "$*" == "info --format {{.ID}}" ]] || return 1
    echo "${DOCKER_ID}"
}

@test 'assert_docker_engine_in_app_vm passes when the engine IDs match' {
    GUEST_ID=engine-a DOCKER_ID=engine-a
    assert_docker_engine_in_app_vm
}

@test 'assert_docker_engine_in_app_vm fails when the engine IDs differ' {
    GUEST_ID=engine-a DOCKER_ID=engine-b
    run assert_docker_engine_in_app_vm
    assert_failure
}

@test 'assert_docker_engine_in_app_vm fails when it cannot read the engine ID in the VM' {
    GUEST_ID='' DOCKER_ID=engine-a
    run assert_docker_engine_in_app_vm
    assert_failure
}

@test 'assert_docker_engine_in_app_vm checks the engine that rdd run reaches' {
    GUEST_ID=engine-a DOCKER_ID=engine-b RUN_DOCKER_ID=engine-a
    assert_docker_engine_in_app_vm rdd run
}
