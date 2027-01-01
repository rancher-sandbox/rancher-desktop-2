# SPDX-License-Identifier: Apache-2.0
# SPDX-FileCopyrightText: SUSE LLC
# SPDX-FileCopyrightText: The Rancher Desktop Authors

# Helpers for the container-command suite (tests/40-docker). Tests drive the
# engine through ctrctl() (commands.bash), so the suite runs against both moby
# and containerd.

# Test image, pinned to a tag. TODO: pin by digest and mirror to ghcr.io to
# avoid Docker Hub pull limits, as the rancher-desktop suite does.
IMAGE_BUSYBOX=busybox:1.36

# Bring up the container engine (per $RDD_CONTAINER_ENGINE) and point the docker
# CLI at it via DOCKER_HOST as needed.  Boots the VM on a run's first file and
# reuses it after (marker in BATS_RUN_TMPDIR).
start_container_engine() {
    if using_docker; then
        start_docker
    else
        start_containerd
    fi
}

# Bring up the moby engine and point the docker CLI at it via DOCKER_HOST. Boots
# the VM on a run's first file and reuses it after (marker in BATS_RUN_TMPDIR).
start_docker() {
    if ! load_var DOCKER_ENGINE_BOOTED; then
        rdd svc delete
        DOCKER_ENGINE_BOOTED=1
        save_var DOCKER_ENGINE_BOOTED
    fi
    # Creates and starts the instance on the first call; a fast no-op afterward.
    rdd set running=true containerEngine.name=moby
    export_docker_host
}

# Point the docker CLI at the moby engine in the App's VM, and check that the
# engine it reaches is that one. On Windows every docker engine listens on the
# same named pipe. When another engine already holds it, rdd's docker bridge
# fails to listen, and rdd logs the error and keeps running. The CLI then
# reaches the other engine, and a test that deletes images would delete that
# engine's.
export_docker_host() {
    if is_windows; then
        DOCKER_HOST="npipe:////./pipe/docker_engine"
    else
        run_e -0 rdd svc paths docker_socket
        DOCKER_HOST="unix://${output}"
    fi
    export DOCKER_HOST
    assert_docker_engine_in_app_vm
}

# `docker info` reports the engine ID, and dockerd stores that ID in its data
# root. The App's VM is named rd. Any arguments go before `docker info`, so a
# test can check the engine behind `rdd run`'s docker context.
# shellcheck disable=SC2120 # the arguments are optional
assert_docker_engine_in_app_vm() { # [command...]
    run_e -0 rdd limavm shell rd sudo cat /var/lib/docker/engine-id
    local id=${output}
    run_e -0 "$@" docker info --format '{{.ID}}'
    assert_output "${id}"
}

# Bring up the containerd engine.  Boots the VM on a run's first file and reuses
# it after (marker in BATS_RUN_TMPDIR).
start_containerd() {
    if ! load_var CONTAINERD_ENGINE_BOOTED; then
        rdd svc delete
        CONTAINERD_ENGINE_BOOTED=1
        save_var CONTAINERD_ENGINE_BOOTED
    fi
    # Creates and starts the instance on the first call; a fast no-op afterward.
    rdd set running=true containerEngine.name=containerd
}

# create_host_tmpdir sets HOST_TMPDIR to a new directory under the home
# directory, for files that the engine CLI reads or writes. nerdctl runs in the
# guest, and on macOS and Linux the guest mounts the home directory but not
# BATS_TEST_TMPDIR. teardown in load.bash removes the directory.
create_host_tmpdir() {
    run -0 mktemp -d "${HOME}/rdd-bats.XXXXXX"
    HOST_TMPDIR=${output}
}

# skip_unless_docker skips a docker-only command when the engine is containerd.
# nerdctl has no equivalent, so the gap is by design.
skip_unless_docker() { # [reason]
    using_docker || skip "${1:-not applicable to the containerd/nerdctl engine}"
}

# docker_has_compose reports whether the docker CLI has a working compose plugin.
docker_has_compose() {
    docker compose version >/dev/null 2>&1
}

# docker_has_build reports whether the docker CLI has the buildx plugin that
# docker build needs.
docker_has_build() {
    docker buildx version >/dev/null 2>&1
}
