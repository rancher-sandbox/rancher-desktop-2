# Environment Variables

RDD uses environment variables prefixed with `RDD_` for configuration and path discovery.

## Configuration Variables

These variables control RDD behavior. Set them before running `rdd` commands.

| Variable | Description | Default |
| --- | --- | --- |
| `RDD_INSTANCE` | Instance identifier. Determines which control plane and directories to use. The `rdd --instance` flag and an `rdd-<instance>` command name override it; see [Side-by-Side Operation](README.md#side-by-side-operation). | `2` |
| `RDD_DEVELOPER_MODE` | Enables developer mode: exposes hidden CLI flags, detects source tree for local builds. | unset |
| `RDD_KEEP_LOGS` | Preserves logs for post-mortem debugging. See [Log Preservation](#log-preservation) for details. | unset |
| `RDD_LOG_DIR` | Override the logging directory; usually used for tests. | unset |
| `RDD_LOG_LEVEL` | Sets the log level (`fatal`, `error`, `warn`, `info`, `debug`, `trace`). Overridden by `--log-level` flag. When unset, defaults to `debug` in developer mode, `warn` otherwise. | unset |
| `RDD_LOG_TITLE` | When set, writes this string as the first line of each new log file. Useful for identifying log files from specific test runs or sessions. | unset |
| `RDD_CACHE_DIR` | Overrides the rdd-wide cache root. The kubectl resolver appends `kubectl/<os>-<arch>/` inside it. | `os.UserCacheDir()`/`rancher-desktop` (e.g. `~/Library/Caches/rancher-desktop` on macOS) |
| `RDD_KUBECTL_MIRROR` | Overrides the Kubernetes release mirror for kubectl downloads. Must serve both the release binaries and the `stable-<major>.<minor>.txt` version markers (see [Version selection](cmd_other.md#version-selection)). | `https://dl.k8s.io` |
| `RDD_TRACE_PACKETS` | Adds `--trace-packets` to the guest vm-switch network setup, logging every packet sent or received. Requires `RDD_KEEP_LOGS`. The daemon reads it, so set it for the command that starts the daemon, such as `rdd svc start`, and set `RDD_KEEP_LOGS` for that command too. It affects throughput and timing, so use it only when diagnosing network failures. | unset |
| `RDD_VM_CPUS` | Sets the app VM's CPU count (`spec.virtualMachine.cpus`) when the App spec leaves it unset (0), in place of the default of 2. Intended for CI, where runner sizing differs from user machines. The daemon reads it, so set it for the command that starts the daemon, such as `rdd svc start`. The App webhook writes the count into the stored App spec, so changing the variable later doesn't change an existing App. A set-but-invalid value is an error, not a fallback. Until the daemon restarts with a valid value or without the variable, the App webhook rejects every create or update of an App that leaves the count unset, so `rdd start` and `rdd set` fail on an instance that doesn't have an App yet. | unset |
| `RDD_VM_TYPE` | Sets the app VM's type (`spec.virtualMachine.vmType`) when the App spec leaves it unset. Intended for running the BATS suites under another hypervisor, such as `qemu` or `krunkit` on macOS. The daemon reads it, so set it for the command that starts the daemon, such as `rdd svc start`. The App webhook writes the value into the stored App spec, so unsetting the variable later doesn't change an existing App. On macOS and Linux, the BATS helpers also add it to the templates of the LimaVMs that they create. A set-but-invalid value is an error, not a fallback. Until the daemon restarts with a valid value or without the variable, the App webhook rejects every create or update of an App that leaves the type unset, so commands such as `rdd start` and `rdd set` fail. The App webhook rejects a type that this host cannot run. | `vz` on macOS, `qemu` on Linux, `wsl2` on Windows |
| `RDD_MOUNT_TYPE` | Sets the app VM's mount type (`spec.virtualMachine.mountType`) when the App spec leaves it unset. Intended for running the BATS suites with another mount type, such as `reverse-sshfs`. The daemon reads it, so set it for the command that starts the daemon, such as `rdd svc start`. The App webhook writes the value into the stored App spec, so unsetting the variable later doesn't change an existing App. On macOS and Linux, the BATS helpers also add it to the templates of the LimaVMs that they create. A set-but-invalid value is an error, not a fallback. Until the daemon restarts with a valid value or without the variable, the App webhook rejects every create or update of an App that leaves the mount type unset, so commands such as `rdd start` and `rdd set` fail. The App webhook rejects a type that the VM type does not accept. | The VM type's default (`virtiofs` for `vz` and `krunkit`, `9p` for `qemu` except `reverse-sshfs` on Windows, `wsl2` for `wsl2`) |

### BATS Test Variables

These variables configure the BATS test framework. They have no effect on `rdd` itself.

| Variable | Description | Default |
| --- | --- | --- |
| `RDD_TRACE` | Enables verbose trace output in BATS tests. | `false` |
| `RDD_NAMESPACE` | Default Kubernetes namespace for BATS controller tests. | `rdd-bats` |
| `RDD_CONTAINER_ENGINE` | Container engine the docker test suite drives (`moby` or `containerd`). | `moby` |
| `RDD_KEEP_RUNNING` | Keeps the control plane running between test files instead of stopping it in `teardown_file`, so a VM-booting suite boots once per run. | unset |

### Internal Variables

`rdd` sets these variables itself; users should leave them alone. They appear here so a developer reading a process tree or strace output can identify them.

| Variable | Description |
| --- | --- |
| `RDD_KUBECTL_RESOLVED` | Recursion guard for the kubectl version resolver. `rdd kubectl` sets it while it probes the cluster's version, so a `kubectl` command that a credential plugin runs skips resolution. The probe runs the credential plugin even for some command lines that kubectl runs without credentials, such as a kuberc alias of `config view`; without the guard, a credential plugin that runs such a command would probe and run itself again, without end. A credential plugin run as a top-level kubectl plugin, such as kubelogin's `kubectl oidc-login get-token`, never probes. `rdd ctl` skips resolution through the in-process `kuberlr.SkipResolver()` helper and does not set it. |

## Path Variables

`rdd svc paths --output=shell` exports these variables. They reflect the paths RDD uses for the current instance and the caches that all instances share; setting them has no effect on RDD's behavior, other than `RDD_LOG_DIR` and `RDD_CACHE_DIR` as listed above.

```shell
source <(rdd svc paths --output=shell)
```

| Variable | Description | Example (macOS, instance `2`) |
| --- | --- | --- |
| `RDD_ARGS_FILE` | Saved startup arguments | `~/Library/Application Support/rancher-desktop-2/args.json` |
| `RDD_BIN_DIR` | Instance bin directory of user-facing executables | `~/.rd2/bin` |
| `RDD_CACHE_DIR` | rdd-wide cache root (shared across instances) | `~/Library/Caches/rancher-desktop` |
| `RDD_CONFIG` | RDD control plane kubeconfig | `~/Library/Application Support/rancher-desktop-2/config.yaml` |
| `RDD_CONTAINERD_SOCKET` | containerd socket (a named pipe on Windows) | `~/.rd2/containerd.sock` |
| `RDD_DIR` | Service instance directory | `~/Library/Application Support/rancher-desktop-2` |
| `RDD_DOCKER_CLI_PLUGINS` | Directory of the bundled Docker CLI plugins | `~/.rd2/docker-cli-plugins` |
| `RDD_DOCKER_SOCKET` | Docker socket (a named pipe on Windows) | `~/.rd2/docker.sock` |
| `RDD_K3S_CONFIG` | Mirror of the in-VM k3s kubeconfig | `~/Library/Application Support/rancher-desktop-2/k3s.yaml` |
| `RDD_KUBECTL_CACHE` | Cache directory for downloaded kubectl binaries (shared across instances) | `~/Library/Caches/rancher-desktop/kubectl/darwin-arm64` |
| `RDD_LIMA_HOME` | Lima home directory | `~/.rd2/lima` |
| `RDD_LOG_DIR` | Log directory | `~/Library/Logs/rancher-desktop-2` |
| `RDD_PATH_MARKER` | File that records that rdd added the bin directory to the Windows user Path | `~/.rd2/.path-managed` |
| `RDD_PID_FILE` | Service PID file | `~/Library/Application Support/rancher-desktop-2/rdd.pid` |
| `RDD_SHORT_DIR` | Short directory path | `~/.rd2` |
| `RDD_STDERR_LOG` | Control plane stderr log | `~/Library/Logs/rancher-desktop-2/rdd.stderr.log` |
| `RDD_STDOUT_LOG` | Control plane stdout log | `~/Library/Logs/rancher-desktop-2/rdd.stdout.log` |
| `RDD_TLS_DIR` | TLS certificate directory | `~/Library/Application Support/rancher-desktop-2/tls` |

The short directory (`RDD_SHORT_DIR`) exists because Lima uses Unix domain sockets with a 104-byte path limit. Placing `LIMA_HOME` under `~/.rd2/lima` instead of the full application support path keeps socket paths short enough.

Path variables are listed alphabetically. To retrieve a single path, pass the key name (lowercase, without the `RDD_` prefix):

```shell
rdd svc paths log_dir
```

## Log Preservation

When `RDD_KEEP_LOGS` is set to any non-empty value, RDD preserves logs that would otherwise be lost:

- **No pruning.** Log rotation normally keeps the five most recent backups and deletes older ones. With `RDD_KEEP_LOGS`, all numbered backups are retained.
- **Survives `svc delete`.** `rdd svc delete` normally removes the log directory. With `RDD_KEEP_LOGS`, the log directory is preserved.
- **Instance logs survive VM deletion.** When a LimaVM resource is deleted, Lima removes the instance directory (which contains hostagent and serial console logs). With `RDD_KEEP_LOGS`, the controller moves all `.log` files to a subdirectory of `RDD_LOG_DIR` named after the instance before deletion. If the subdirectory already exists (from a previous deletion), a numbered suffix is used (e.g., `opensuse.2/`).

### Log rotation

Both service logs (`rdd.stdout`, `rdd.stderr`) and hostagent logs (`ha.stdout`, `ha.stderr`) are rotated on each start: the active file is renamed to a numbered backup (e.g., `ha.stderr.1.log`), and a fresh file is created. Serial console logs (`serial`, `serialp`, `serialv`) are rotated the same way, but no new file is created — the VM driver creates it.

### BATS defaults

BATS tests set `RDD_KEEP_LOGS=1` by default (in `bats/helpers/defaults.bash`), so all test logs are preserved for CI artifact collection. The collection script (`scripts/collect-bats-logs.sh`) gathers both service logs and preserved instance logs into a single output directory.
