# SPDX-License-Identifier: Apache-2.0
# SPDX-FileCopyrightText: SUSE LLC
# SPDX-FileCopyrightText: The Rancher Desktop Authors

load '../../helpers/load'

# Kubernetes context controller tests — verify that the kubernetes controller
# creates and cleans up the rancher-desktop-{instance} context in
# ~/.kube/config, sets current-context when appropriate, and reports the
# KubernetesReady condition on the App resource.

APP_NAME="app"
# The resolver does not accept the embedded kubectl for a 1.32 server, so
# when the kubectl cache does not hold a v1.32 or v1.33 kubectl (a fresh CI
# runner), the first `rdd kubectl --context` fetches one from dl.k8s.io. If
# dl.k8s.io is unreachable, the resolver falls back to the embedded kubectl
# and the tests still pass. But a download that starts and then fails makes
# the tests fail.
K3S_VERSION="1.32.0"
CONTEXT_NAME="rancher-desktop-${RDD_INSTANCE}"

local_setup_file() {
    # Isolate ~/.kube/config so tests never touch the developer's real kubeconfig.
    # Set KUBECONFIG before starting the service so the controller process inherits
    # it; service.Start uses exec.Command without an explicit Env, so it inherits
    # the caller's environment.
    #
    # On Windows, rdd.exe is a native binary: it interprets /tmp/... as a path
    # from the drive root (C:\tmp\...) rather than MSYS2's /tmp which maps to a
    # different location. cygpath -m produces a mixed-format path (C:/msys64/...)
    # that both native Windows processes and MSYS2 agree on.
    if is_msys; then
        run -0 cygpath -m "${BATS_FILE_TMPDIR}/kube/config"
        KUBECONFIG="${output}"
    elif is_windows; then
        # Under WSL2 rdd is also a native binary; wslpath -m produces the
        # Windows-format path it expects.
        run -0 wslpath -m "${BATS_FILE_TMPDIR}/kube/config"
        KUBECONFIG="${output}"
    else
        KUBECONFIG="${BATS_FILE_TMPDIR}/kube/config"
    fi
    export KUBECONFIG
    mkdir -p "$(dirname "${KUBECONFIG}")"

    rdd svc delete
    rdd set --wait=false running=true kubernetes.enabled=true kubernetes.version="${K3S_VERSION}"
    # VM boot plus k3s startup can run several minutes on a slow CI runner, so
    # allow up to 900s to match app.bats. The outer bats-with-timeout still caps
    # the overall suite.
    rdd ctl wait --for=condition=KubernetesReady app/"${APP_NAME}" --timeout=900s
}

kube_current_context() {
    [[ -f "${KUBECONFIG}" ]] || {
        echo ""
        return 0
    }

    rdd kubectl config current-context 2>/dev/null || echo ""
}

kube_context_exists() { # <context-name>
    [[ -f "${KUBECONFIG}" ]] || return 1
    run -0 rdd kubectl config get-contexts -o name
    grep --quiet --line-regexp "$1" <<<"${output}"
}

kube_cluster_exists() { # <cluster-name>
    [[ -f "${KUBECONFIG}" ]] || return 1
    run -0 rdd kubectl config get-clusters
    grep --quiet --line-regexp "$1" <<<"${output}"
}

kube_user_exists() { # <user-name>
    [[ -f "${KUBECONFIG}" ]] || return 1
    run -0 rdd kubectl config get-users
    grep --quiet --line-regexp "$1" <<<"${output}"
}

kube_current_context_is() { # <expected-context>
    run rdd kubectl config current-context
    assert_output "$1"
}

@test "KubernetesReady condition is True when k3s is running" {
    run -0 rdd ctl get app "${APP_NAME}" \
        -o jsonpath='{.status.conditions[?(@.type=="KubernetesReady")].status}'
    assert_output "True"
}

@test "KubernetesReady reason is Ready" {
    run -0 rdd ctl get app "${APP_NAME}" \
        -o jsonpath='{.status.conditions[?(@.type=="KubernetesReady")].reason}'
    assert_output "Ready"
}

@test "kubernetes controller creates context entry in user kubeconfig" {
    kube_context_exists "${CONTEXT_NAME}"
}

@test "kubernetes controller creates cluster entry in user kubeconfig" {
    kube_cluster_exists "${CONTEXT_NAME}"
}

@test "kubernetes controller creates user entry in user kubeconfig" {
    kube_user_exists "${CONTEXT_NAME}"
}

@test "context entry points to the instance k3s API server" {
    # Read the server URL from the instance kubeconfig (written by k3s).
    run -0 rdd svc paths k3s_config
    instance_kubeconfig="${output}"

    run -0 rdd kubectl --kubeconfig="${instance_kubeconfig}" \
        config view -o jsonpath='{.clusters[0].cluster.server}'
    expected_server="${output}"

    run -0 rdd kubectl config view \
        -o jsonpath="{.clusters[?(@.name==\"${CONTEXT_NAME}\")].cluster.server}"
    assert_output "${expected_server}"
}

@test "rdd run targets the instance Kubernetes context" {
    # rdd run points KUBECONFIG at a separate kubeconfig it maintains, whose
    # current context is the instance, so a client talks to this cluster
    # regardless of the user's selected context. config current-context reads
    # the file without contacting the cluster. The user's kubeconfig is untouched.
    run_e -0 rdd run rdd kubectl config current-context
    assert_output "${CONTEXT_NAME}"
}

@test "rdd run kubectl reaches the instance cluster" {
    # current-context (above) proves the maintained kubeconfig names the
    # instance, not that it reaches the right cluster. The kube-system
    # namespace UID is a stable per-cluster identity: read it through the
    # known-good shared context and through rdd run's maintained config, and
    # require the two to match.
    run_e -0 rdd kubectl --context "${CONTEXT_NAME}" \
        get namespace kube-system -o jsonpath='{.metadata.uid}'
    expected_uid=${output}

    run_e -0 rdd run rdd kubectl get namespace kube-system \
        -o jsonpath='{.metadata.uid}'
    assert_output "${expected_uid}"
}

@test "rdd run prepends the instance bin directory to PATH" {
    # The instance bin directory leads PATH so tools bundled with the
    # instance shadow any global ones for the duration of the command.
    run_e -0 rdd run printenv PATH
    # MSYS2's printenv rewrites PATH into POSIX form, and paths.bash exports
    # RDD_BIN_DIR in that form too.
    assert_equal "${output%%:*}" "${RDD_BIN_DIR}"
}

@test "kubernetes controller sets current-context when no healthy context exists" {
    # The current-context probe runs in a goroutine after KubernetesReady is
    # set; poll until it resolves.
    try --max 6 --delay 2 -- kube_current_context_is "${CONTEXT_NAME}"

    run -0 kube_current_context
    assert_output "${CONTEXT_NAME}"
}

@test "a running cluster does not take over the user's current-context" {
    # Point current-context at a context whose server refuses connections. The
    # takeover check runs only on the reconcile that turns KubernetesReady
    # True, so while Kubernetes keeps running the user's choice must survive,
    # even though its cluster is unreachable. (The old check switched it to the
    # instance within 15s.)
    rdd kubectl config set-cluster unreachable --server="https://127.0.0.1:1"
    rdd kubectl config set-context unreachable --cluster=unreachable
    rdd kubectl config use-context unreachable

    # Wait past the 15s healthy-requeue interval so at least one reconcile runs
    # without flipping KubernetesReady; none should probe current-context.
    sleep 20

    run -0 kube_current_context
    assert_output "unreachable"

    # Restore the instance context for the tests that follow.
    rdd kubectl config use-context "${CONTEXT_NAME}"
}

# --- Host connectivity ---

# k3s applies coredns and traefik asynchronously, so wait for each to exist
# before its rollout. Use rollout status, not --for=condition=Available, which
# k3s reports True for coredns with zero ready pods (one replica, maxUnavailable:1).
wait_for_k3s_bootstrap() {
    for deployment in coredns traefik; do
        rdd kubectl --context "${CONTEXT_NAME}" wait --for=create \
            deployment/"${deployment}" --namespace kube-system --timeout=300s
        rdd kubectl --context "${CONTEXT_NAME}" rollout status \
            deployment/"${deployment}" --namespace kube-system --timeout=300s
    done
}

@test "NodePort service is reachable from the host" {
    # Deploy nginx behind a NodePort service and reach it from the host. k3s
    # opens the NodePort on the node's 0.0.0.0; the Lima template forwards
    # that port to the host, so localhost:<nodePort> reaches the application.

    # The 240s rollout below is tight on a slow CI runner. KubernetesReady is
    # True as soon as the node is Ready, so coredns and traefik are still
    # starting, and a cold pull of nginx would take more of the 240s. So wait
    # for coredns and traefik, and pull nginx with docker, before deploying.
    # docker's pull puts nginx's blobs in containerd's content store, and every
    # namespace shares that store. The deployment names nginx without a tag,
    # so kubelet pulls it under Always, but that pull finds the blobs and
    # fetches only the manifest. But the pull still unpacks the layers,
    # because each namespace keeps its own snapshots.
    wait_for_k3s_bootstrap
    # `rdd run` selects the instance's docker context. On Windows that context
    # points at the named pipe that every docker engine listens on (see
    # export_docker_host), so check the engine it reaches.
    assert_docker_engine_in_app_vm rdd run
    rdd run docker pull --quiet nginx

    rdd kubectl --context "${CONTEXT_NAME}" create deployment test-connect --image=nginx
    rdd kubectl --context "${CONTEXT_NAME}" expose deployment test-connect \
        --name=test-connect --port=80 --type=NodePort
    rdd kubectl --context "${CONTEXT_NAME}" rollout status deployment/test-connect --timeout=240s

    run_e -0 rdd kubectl --context "${CONTEXT_NAME}" get service test-connect \
        -o jsonpath='{.spec.ports[0].nodePort}'
    node_port=${output}

    # The pod must become an endpoint, kube-proxy must program the NodePort,
    # and Lima must forward it to the host; poll until nginx answers.
    try --max 40 --delay 3 -- \
        assert_http_body "http://localhost:${node_port}" --partial "Welcome to nginx"

    rdd kubectl --context "${CONTEXT_NAME}" delete service test-connect
    rdd kubectl --context "${CONTEXT_NAME}" delete deployment test-connect
}

@test "KubernetesReady=NotApplicable when kubernetes is disabled" {
    rdd set running=true kubernetes.enabled=false
    run -0 rdd ctl get app "${APP_NAME}" \
        -o jsonpath='{.status.conditions[?(@.type=="KubernetesReady")].reason}'
    assert_output "NotApplicable"
}

@test "kubernetes controller removes context entries when kubernetes is disabled" {
    # removeKubeContext runs synchronously in Reconcile; the context should be
    # gone by the time KubernetesReady=NotApplicable is stamped (which rdd set
    # above already waited for via Settled).
    run -1 kube_context_exists "${CONTEXT_NAME}"
    run -1 kube_cluster_exists "${CONTEXT_NAME}"
    run -1 kube_user_exists "${CONTEXT_NAME}"
}

@test "current-context is cleared when kubernetes is disabled" {
    run -0 kube_current_context
    refute_output "${CONTEXT_NAME}"
}

@test "re-enable kubernetes to set up cleanup test" {
    rdd set --wait=false running=true kubernetes.enabled=true kubernetes.version="${K3S_VERSION}"
    # Allow 900s for VM boot plus k3s startup on a slow CI runner (see local_setup_file).
    rdd ctl wait --for=condition=KubernetesReady app/"${APP_NAME}" --timeout=900s
}

@test "current-context is set again after re-enabling kubernetes" {
    try --max 6 --delay 2 -- kube_current_context_is "${CONTEXT_NAME}"
}

@test "stopping VM clears current-context" {
    rdd set running=false
    # removeKubeContext fires on the NotRunning reconcile; poll until done.
    try --max 10 --delay 1 --until-fail -- kube_context_exists "${CONTEXT_NAME}"
    run -0 kube_current_context
    refute_output "${CONTEXT_NAME}"
}

@test "stopping VM removes context from user kubeconfig" {
    run -1 kube_context_exists "${CONTEXT_NAME}"
    run -1 kube_cluster_exists "${CONTEXT_NAME}"
    run -1 kube_user_exists "${CONTEXT_NAME}"
}
