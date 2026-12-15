# SPDX-License-Identifier: Apache-2.0
# SPDX-FileCopyrightText: SUSE LLC
# SPDX-FileCopyrightText: The Rancher Desktop Authors

load '../../helpers/load'

# Image copier tests: verify that rd-image-copier copies the image records
# of docker (containerd namespace moby) and nerdctl (namespace default) into
# k8s.io, so pods can run docker's and nerdctl's images.
#
# The tests run in order and share state. Later tests use images that
# earlier ones pulled and tagged, and the last two tests restart the VM.

APP_NAME="app"
VM_NAME="rd"
# The comment on K3S_VERSION in kube-context.bats applies here too.
K3S_VERSION="1.32.0"
CONTEXT_NAME="rancher-desktop-${RDD_INSTANCE}"

local_setup_file() {
    # Isolate the Docker config and the kubeconfig from the developer's real
    # ones; see engine-docker.bats and kube-context.bats for the Windows paths.
    if is_windows; then
        run -0 cygpath -m "${BATS_FILE_TMPDIR}/docker-config"
        DOCKER_CONFIG=${output}
    else
        DOCKER_CONFIG="${BATS_FILE_TMPDIR}/docker-config"
    fi
    export DOCKER_CONFIG
    mkdir -p "${DOCKER_CONFIG}"

    if is_msys; then
        run -0 cygpath -m "${BATS_FILE_TMPDIR}/kube/config"
        KUBECONFIG="${output}"
    elif is_windows; then
        run -0 wslpath -m "${BATS_FILE_TMPDIR}/kube/config"
        KUBECONFIG="${output}"
    else
        KUBECONFIG="${BATS_FILE_TMPDIR}/kube/config"
    fi
    export KUBECONFIG
    mkdir -p "$(dirname "${KUBECONFIG}")"

    rdd svc delete
    rdd set --wait=false running=true kubernetes.enabled=true kubernetes.version="${K3S_VERSION}"
    rdd ctl wait --for=condition=KubernetesReady app/"${APP_NAME}" --timeout=900s

    if is_windows; then
        export DOCKER_HOST="npipe:////./pipe/docker_engine"
    else
        run_e -0 rdd svc paths docker_socket
        export DOCKER_HOST="unix://${output}"
    fi
}

guest() {
    rdd limavm shell "${VM_NAME}" sudo "$@"
}

# k3s runs on the guest's system containerd, not its embedded one.
crictl() {
    guest k3s crictl --runtime-endpoint unix:///run/containerd/containerd.sock "$@"
}

kube() {
    rdd kubectl --context "${CONTEXT_NAME}" "$@"
}

# Print the target digest of the record <name> (a full containerd name, such
# as docker.io/library/busybox:latest) in <namespace>; print nothing when the
# record is missing.
image_target() { # <namespace> <name>
    run_e -0 guest ctr --namespace "$1" images ls "name==$2"
    local line
    local fields
    # Columns: REF TYPE DIGEST SIZE PLATFORMS LABELS
    for line in "${lines[@]}"; do
        read -r -a fields <<<"${line}"
        if [[ ${fields[0]} == "$2" ]]; then
            echo "${fields[2]}"
            return
        fi
    done
}

assert_k8s_target() { # <name> <digest>
    run -0 image_target k8s.io "$1"
    assert_output "$2"
}

# Wait until the k8s.io record for <name> has the same target as the record
# in <namespace>, so a test does not race the copier.
wait_for_copy() { # <namespace> <name>
    run -0 image_target "$1" "$2"
    assert_output
    local digest=${output}
    try --max 24 --delay 5 -- assert_k8s_target "$2" "${digest}"
}

# Start a run-once pod.
run_pod() { # <name> <image> <pull-policy> [command...]
    local name=$1
    local image=$2
    local policy=$3
    shift 3
    if [[ $# -eq 0 ]]; then
        kube run "${name}" --image="${image}" --image-pull-policy="${policy}" --restart=Never
    else
        kube run "${name}" --image="${image}" --image-pull-policy="${policy}" --restart=Never \
            --command -- "$@"
    fi
}

wait_for_pod_succeeded() { # <name>
    kube wait --for=jsonpath='{.status.phase}'=Succeeded pod/"$1" --timeout=180s
}

wait_for_pod_ready() { # <name>
    kube wait --for=condition=Ready pod/"$1" --timeout=180s
}

assert_pod_log() { # <name> [assert_output args...]
    local name=$1
    shift
    run_e -0 kube logs pod/"${name}"
    assert_output "$@"
}

assert_pull_failed() { # <pod>
    run_e -0 kube get pod/"$1" --output=jsonpath='{.status.containerStatuses[0].state.waiting.reason}'
    assert_output --regexp '^(ErrImagePull|ImagePullBackOff)$'
}

# Without Kubernetes, the copier exits after it removes its copies.
assert_copier_exited() {
    run_e -0 guest systemctl show --property=ActiveState,ExecMainCode,ExecMainStatus rd-image-copier
    assert_line ActiveState=inactive
    assert_line ExecMainCode=1
    assert_line ExecMainStatus=0
}

assert_cri_image_gone() { # <image-id>
    run_e -0 crictl images --quiet
    refute_line "$1"
}

# Prints "alpine" or "busybox", whichever image the container runs.
DISTRO_CHECK='if [ -e /etc/alpine-release ]; then echo alpine; else echo busybox; fi'

@test "a pod runs a docker-only image" {
    docker pull --quiet busybox
    docker tag busybox rd-copier-test/docker-only:v1
    wait_for_copy moby docker.io/rd-copier-test/docker-only:v1

    run_pod docker-only rd-copier-test/docker-only:v1 Never echo docker-only
    wait_for_pod_succeeded docker-only
    assert_pod_log docker-only "docker-only"

    # CRI creates a sha256: ID record for a copied record only when it claims
    # the record. The copier labels its copies as CRI's, so k8s.io doesn't
    # have an ID record for this image.
    run_e -0 crictl inspecti --output go-template --template '{{.status.id}}' \
        docker.io/rd-copier-test/docker-only:v1
    assert_output
    image_id=${output}
    run_e -0 guest ctr --namespace k8s.io images ls --quiet
    refute_line "${image_id}"
}

@test "the copier restores a copy deleted from k8s.io" {
    docker tag busybox rd-copier-test/restore:v1
    wait_for_copy moby docker.io/rd-copier-test/restore:v1
    # This stands in for kubelet's image garbage collection.
    guest ctr --namespace k8s.io images rm docker.io/rd-copier-test/restore:v1
    wait_for_copy moby docker.io/rd-copier-test/restore:v1
}

@test "an Always pod ignores docker's copy and tries to pull from the registry" {
    # The registry doesn't have this image, so the pull fails even though
    # k8s.io has docker's copy.
    run_pod always-docker-only rd-copier-test/docker-only:v1 Always echo docker-only
    try --max 24 --delay 5 -- assert_pull_failed always-docker-only
}

@test "a pod runs docker's image when docker and nerdctl both have the tag" {
    # Tag with nerdctl first, so the copier must replace nerdctl's copy in
    # k8s.io when docker tags the same name.
    guest nerdctl pull --quiet alpine
    guest nerdctl tag alpine rd-copier-test/both:v1
    wait_for_copy default docker.io/rd-copier-test/both:v1

    docker tag busybox rd-copier-test/both:v1
    wait_for_copy moby docker.io/rd-copier-test/both:v1

    run_pod both rd-copier-test/both:v1 Never sh -c "${DISTRO_CHECK}"
    wait_for_pod_succeeded both
    assert_pod_log both "busybox"
}

@test "the copier skips an image for another platform" {
    run_e -0 guest uname -m
    if [[ ${output} == x86_64 ]]; then
        platform=linux/arm64
    else
        platform=linux/amd64
    fi
    docker pull --quiet --platform "${platform}" alpine:3.20
    docker tag alpine:3.20 rd-copier-test/foreign:v1
    # The copier handles events in order, so once it has copied a later tag it
    # has handled this one.
    docker tag busybox rd-copier-test/after-foreign:v1
    wait_for_copy moby docker.io/rd-copier-test/after-foreign:v1
    run -0 image_target k8s.io docker.io/rd-copier-test/foreign:v1
    refute_output
}

@test "an IfNotPresent pod runs the new image after docker moves the tag" {
    docker tag busybox rd-copier-test/rebuild:v1
    wait_for_copy moby docker.io/rd-copier-test/rebuild:v1
    run_pod rebuild-1 rd-copier-test/rebuild:v1 IfNotPresent sh -c "${DISTRO_CHECK}"
    wait_for_pod_succeeded rebuild-1
    assert_pod_log rebuild-1 "busybox"

    docker pull --quiet alpine
    docker tag alpine rd-copier-test/rebuild:v1
    wait_for_copy moby docker.io/rd-copier-test/rebuild:v1
    run_pod rebuild-2 rd-copier-test/rebuild:v1 IfNotPresent sh -c "${DISTRO_CHECK}"
    wait_for_pod_succeeded rebuild-2
    assert_pod_log rebuild-2 "alpine"
}

@test "after docker rmi, k8s.io keeps a running pod's image until the pod is gone" {
    # Use an image for this pod alone. The earlier tests don't run
    # busybox:musl, and once docker drops that tag, rd-copier-test/rmi:v1 is
    # the image's only name in docker and in k8s.io.
    docker pull --quiet busybox:musl
    docker tag busybox:musl rd-copier-test/rmi:v1
    docker rmi busybox:musl
    wait_for_copy moby docker.io/rd-copier-test/rmi:v1
    run_pod rmi rd-copier-test/rmi:v1 Never sleep 3600
    wait_for_pod_ready rmi

    # crictl images --quiet ignores its image argument and lists every ID.
    run_e -0 crictl inspecti --output go-template --template '{{.status.id}}' \
        docker.io/rd-copier-test/rmi:v1
    assert_output
    image_id=${output}
    run -0 image_target k8s.io docker.io/rd-copier-test/rmi:v1
    assert_output
    k8s_target=${output}

    docker rmi rd-copier-test/rmi:v1
    # The copier handles events in order, so once it has copied a later tag it
    # has handled the deletion.
    docker tag busybox rd-copier-test/after-rmi:v1
    wait_for_copy moby docker.io/rd-copier-test/after-rmi:v1
    assert_k8s_target docker.io/rd-copier-test/rmi:v1 "${k8s_target}"
    crictl inspecti docker.io/rd-copier-test/rmi:v1

    kube delete pod/rmi
    # kubelet removes a deleted pod's containers in its periodic garbage
    # collection; the copier deletes the image after that.
    try --max 36 --delay 5 -- assert_cri_image_gone "${image_id}"
}

@test "an Always pod pulls the registry's image instead of docker's, and a copier restart leaves it" {
    docker tag busybox hello-world:latest
    wait_for_copy moby docker.io/library/hello-world:latest

    run_pod always hello-world Always
    wait_for_pod_succeeded always
    assert_pod_log always --partial "Hello from Docker!"

    run -0 image_target moby docker.io/library/hello-world:latest
    moby_target=${output}
    run -0 image_target k8s.io docker.io/library/hello-world:latest
    assert_output
    refute_output "${moby_target}"
    k8s_target=${output}

    # The unit is Type=notify and signals ready after its startup reconcile,
    # so systemctl restart returns only after that pass has run.
    guest systemctl restart rd-image-copier
    assert_k8s_target docker.io/library/hello-world:latest "${k8s_target}"

    # An event on the name leaves the pull alone while docker's record is older
    # than the pull. docker's record wins over nerdctl's, so nerdctl's tag
    # doesn't change the source.
    guest nerdctl tag alpine hello-world:latest
    docker tag busybox rd-copier-test/after-always:v1
    wait_for_copy moby docker.io/rd-copier-test/after-always:v1
    assert_k8s_target docker.io/library/hello-world:latest "${k8s_target}"
    guest nerdctl rmi hello-world:latest
}

@test "a pod starts after docker system prune" {
    # The prune removes only docker's images. In k8s.io, CRI has owned the
    # hello-world record since the previous test's pull, so the copier leaves
    # it alone, and the copier never touches k3s's pause image.
    run -0 image_target k8s.io docker.io/library/hello-world:latest
    assert_output
    k8s_target=${output}
    docker system prune --all --force
    # The prune leaves docker without an image to tag, so nerdctl's tag is the
    # barrier for the prune's deletions.
    guest nerdctl tag alpine rd-copier-test/after-prune:v1
    wait_for_copy default docker.io/rd-copier-test/after-prune:v1
    # An IfNotPresent pod would pull the image again, so check the record
    # before running one.
    assert_k8s_target docker.io/library/hello-world:latest "${k8s_target}"
    run_pod after-prune hello-world IfNotPresent
    wait_for_pod_succeeded after-prune
    assert_pod_log after-prune --partial "Hello from Docker!"
}

# A failed reconcile can leave a k8s.io record unchanged, and so can an event
# that the copier can't read. The copier logs an error in both cases. A test
# above that expects a record to stay the same passes either way, so this
# test checks the journal for that error.
#
# The `rdd svc delete` in local_setup_file gives this file a new VM, so the
# copier's journal holds only lines from this file's tests. The two tests
# below restart the VM, and the journal may not keep an earlier boot's lines,
# so this test runs before them.
@test "the copier didn't log an error" {
    run_e -0 guest journalctl --unit=rd-image-copier --output=cat
    assert_output --partial " INFO copied image "
    refute_output --partial " ERROR "
}

# This test runs near the end because switching the engine restarts the VM.
# It switches because buildkitd runs only under the containerd engine.
@test "a pod runs an image built by nerdctl" {
    rdd set containerEngine.name=containerd
    rdd ctl wait --for=condition=KubernetesReady app/"${APP_NAME}" --timeout=900s

    # The build directory isn't in /tmp. On WSL the guest's nerdctl runs in
    # the namespaces of network-namespace.service, which has a /tmp of its
    # own, so a directory made under /tmp here doesn't exist for nerdctl.
    script='mkdir -p /root/rd-copier-test-build && cd /root/rd-copier-test-build'
    script+=' && printf "FROM busybox\nRUN echo nerdctl-built >/marker\n" >Dockerfile'
    script+=' && nerdctl build --tag rd-copier-test/nerdctl-built:v1 .'
    guest sh -c "${script}"
    wait_for_copy default docker.io/rd-copier-test/nerdctl-built:v1

    run_pod nerdctl-built rd-copier-test/nerdctl-built:v1 Never cat /marker
    wait_for_pod_succeeded nerdctl-built
    assert_pod_log nerdctl-built "nerdctl-built"
}

# This test runs last because turning Kubernetes off restarts the VM.
@test "without Kubernetes, the copier removes its copies" {
    rdd set kubernetes.enabled=false
    try --max 24 --delay 5 -- assert_copier_exited
    run_e -0 guest ctr --namespace k8s.io images ls --quiet 'labels."io.rancherdesktop.copied-from"'
    refute_output
    run -0 image_target default docker.io/rd-copier-test/nerdctl-built:v1
    assert_output
}
