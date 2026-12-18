# Lima API

The `lima.rancherdesktop.io` API group includes resources managed by Lima, including `LimaVM`, `LimaDisk`, and `LimaNetwork`.

## LimaVM

A `LimaVM` resource represents a VM managed by this `rdd` instance.

`LimaVM` resources can be created in different namespaces, but the VM names must be unique across the whole `rdd` instance.

Grouping VMs in namespace is useful for creating snapshots of related VMs, and for managing the lifecycle to stop or delete all VMs inside a namespace.

### Example `LimaVM` object

```yaml
apiVersion: lima.rancherdesktop.io/v1alpha1
kind: LimaVM
metadata:
  name: alpine
  namespace: default
  annotations:
    lima.rancherdesktop.io/resetRequested: "2025-10-12T08:00:00Z"
    lima.rancherdesktop.io/restartRequested: "2025-10-12T10:30:00Z"
spec:
  running: true
  templateRef:
    name: alpine
    namespace: lima-templates
  params:
    DOCKER_ROOTFUL: "true"
  disks:
  - name: alpine-data
    mountPoint: /data
status:
  templateConfigMap: alpine-template
  observedTemplateResourceVersion: "12345"
  observedGeneration: 4
  restartNeeded: false
  restartCount: 3
  conditions:
  - type: Created
    status: "True"
    reason: Created
    message: Lima instance created successfully
  - type: Running
    status: "True"
    reason: Started
    message: Lima instance started successfully
```

- **metadata.annotations**: Request actions from the reconciler. All annotations use the `lima.rancherdesktop.io/` prefix.

    | Annotation | Description |
    |------------|-------------|
    | `restartRequested` | Triggers a restart. The reconciler translates the annotation to `status.restartNeeded` and removes it. Set to any value (e.g., a timestamp). |
    | `resetRequested` | Triggers a reset: delete the instance and recreate it with the same template and params. Set to any value. |

- **spec.running**: Set to `true` when the instance should be running, set to `false` when it should be stopped.

- **spec.templateRef**: Specifies the `lima.yaml` template for the machine. The template must pass Lima validation or the `LimaVM` creation will fail. 

    Initially the only way to specify a template is via a ConfigMap that will store the "fully embedded" template under the `template` key. It cannot reference external base templates or scripts. This will change eventually when `spec.templateRef.name` can also be set to a URL. The default for `spec.templateRef.namespace` is the same as `metadata.namespace`.

    The `LimaVM` controller will create a new ConfigMap (in `metadata.namespace`) with the `metadata.name` and a `"-template"` suffix to store a copy of the validated template. This name is stored under `status.templateConfigMap`. The original `spec.templateRef` source is never accessed again after this, and can be modified or deleted without affecting the `LimaVM` resource. The `spec.templateRef` is immutable after creation and only serves as documentation.

    The `status.templateConfigMap` can be modified, but must pass Lima validation for the update to succeed. If `spec.running` is `true` and the template has changed, then the instance will be restarted. The `status.templateConfigMap` cannot be deleted, except by deleting the `LimaVM` resource itself, which will clean up owned resources automatically.

    Admission also checks the template against the host. It rejects the template when the host doesn't offer its VM type or can't run it, when that VM type can't run the template's arch on this host, or when that VM type doesn't accept the template's mount type. So a dry run reports the problem before the `LimaVM` exists. rdd offers only the VM types built into it, so admission also rejects a template that sets `vmType` to an external Lima driver. A template without `vmType` is checked as Lima's default for the host and the template's arch. On an update, the VM type and arch checks run only when the update changes the template's `vmType` or `arch`, and the mount type check only when it changes `vmType`, `arch` or `mountType`. So a VM whose type later stops being available can still have its template edited and can still be deleted. A new mount type is still checked against the VM type, but the VM type isn't checked against the host.

    When the first image for the instance's arch has a location starting with `embedded:`, the controller uses the distro image built into the binary that runs it, `rdd` or a standalone `lima-controller`. That image is the raw disk image, or on Windows the rootfs tarball that WSL2 imports. A binary built without the image fails to create such an instance and sets `Created` to `False` with reason `CreateFailed`. Lima downloads and decompresses any other image itself, and needs `xz` on the host for an `.xz` one.

- **spec.params** (not implemented yet): Override `spec.params` settings in the template. These values will be merged with the template before validation, and when creating/updating the `lima.yaml` file of the actual instance on disk.

    If the template provisioning scripts are properly parameterized, then the instance settings can be modified by just updating `spec.params`, which is simpler than modifying the `template` inside the ConfigMap. If `spec.running` is `true` then changing `spec.params` will restart the instance.

- **spec.disks** (not implemented yet): The disks to attach to the instance. Each entry names a [`LimaDisk`](#limadisk) in the `LimaVM`'s namespace. An entry can also set `mountPoint`, which defaults to `/mnt/lima-<name>`, and `mount`, which defaults to `true`. Setting `mount` to `false` attaches the disk without mounting it. The webhook rejects the mount points that Lima rejects, such as a relative path, a system directory like `/etc`, or the guest user's home. The controller writes these entries into the instance's `lima.yaml` as Lima `additionalDisks`, each with the `fsType` of its `LimaDisk`.

    The ConfigMap validator rejects a template that lists `additionalDisks`, so the `LimaVM` objects show which VMs use a disk.

    A `LimaVM` can list a disk before its `LimaDisk` exists. The controller starts the instance only when every listed disk has a `LimaDisk` whose `Ready` condition is `True`. Until then it sets `Running` to `False` with reason `DiskNotReady`. It watches `LimaDisk` objects, so it starts the instance once its disks are ready. Lima locks a disk to the instance that uses it, so a second instance that lists the same disk fails to start while the first one runs.

    Changing `spec.disks` rewrites `lima.yaml` and, like a template change, restarts the instance if it is running. Removing a disk from the list leaves the `LimaDisk` and its data alone.

- **status.observedGeneration** (not implemented yet): The `metadata.generation` last applied to `lima.yaml`. A spec change, such as an edit of `spec.disks`, changes the generation but not the template ConfigMap, so `status.observedTemplateResourceVersion` alone would miss it. When either field is out of date, the reconciler builds the instance's `lima.yaml` from the template and `spec.disks`, then compares the result with the file on disk. If they differ, it writes the new file and restarts the instance if it is running, as it does for a template change.

- **status.templateConfigMap**: Name of the ConfigMap containing the validated template. The reconciler creates this ConfigMap after copying and validating the template from `spec.templateRef`. This ConfigMap is owned by the LimaVM and deleted automatically when the LimaVM is deleted.

- **status.observedTemplateResourceVersion**: Tracks the `resourceVersion` of the template ConfigMap last applied to the instance. When this differs from the ConfigMap's current `resourceVersion`, the reconciler compares the on-disk template with the ConfigMap data. If they differ, it writes the new template and restarts the instance (if running). For running instances, the version update is deferred until the restart has stopped the old instance and set `Running=False`. So a match means that the next boot uses the new template. To confirm that the change has been fully applied, wait for the match and then for `Running=True`. If the template data is identical (e.g. a label-only ConfigMap update), it records the new version without restarting.

- **status.restartNeeded**: Indicates a restart has been requested but not yet executed. The reconciler sets this field when it processes a `restartRequested` annotation or detects a template change on a running instance. The reconciler clears the flag when stopping the instance (before the restart begins), not after the restart completes. When the instance is already stopped, the reconciler clears the flag immediately. When the instance is starting, the reconciler waits for boot to finish before stopping.

- **status.restartCount**: Tracks how many times the instance has reached the Running state. The reconciler increments this counter each time it sets `Running=True/Started`. Because the next value is predictable, callers can use `kubectl wait --for=jsonpath` to block until a restart completes — something `lastTransitionTime` cannot support since `kubectl wait` matches exact values, not comparisons.

- **status.conditions**: Standard Kubernetes conditions tracking the LimaVM state.

    | Type      | Status    | Reason         | Description                                                  |
    |-----------|-----------|----------------|--------------------------------------------------------------|
    | `Created` | `Unknown` | `Pending`      | Reconciler has seen the resource; creation not yet attempted |
    | `Created` | `True`    | `Created`      | Lima instance exists on disk and is ready                    |
    | `Created` | `False`   | `CreateFailed` | Instance creation or preparation failed                      |
    | `Running` | `False`   | `Starting`     | Hostagent launched, VM booting                               |
    | `Running` | `True`    | `Started`      | Lima instance is running                                     |
    | `Running` | `False`   | `Stopped`      | Lima instance is stopped                                     |
    | `Running` | `False`   | `StartFailed`  | Lima instance failed to start                                |
    | `Running` | `False`   | `StopFailed`   | Lima instance failed to stop cleanly                         |
    | `Running` | `False`   | `DiskNotReady` | A `LimaDisk` in `spec.disks` is missing or not ready         |
    | `Running` | `Unknown` | `Reconciling`  | Controller restarted; instance state not yet verified        |

    ```mermaid
    stateDiagram-v2
      [*] --> Created=Unknown/Pending: Resource created
      Created=Unknown/Pending --> Created=True/Created: Lima instance created
      Created=Unknown/Pending --> Created=False/CreateFailed: Creation failed
      Created=True/Created --> Running=False/Starting: Hostagent launched
      Created=True/Created --> Running=False/StartFailed: lima.yaml cannot load
      Created=True/Created --> Running=False/DiskNotReady: Disk not ready
      Running=False/DiskNotReady --> Running=False/Starting: Disks ready
      Running=False/Starting --> Running=True/Started: VM running
      Running=False/Starting --> Running=False/StartFailed: Start failed
      Running=True/Started --> Running=False/Stopped: VM stopped
      Running=True/Started --> Running=False/StopFailed: Stop failed
    ```

    The App reconciler forwards each `Running` reason ending in `Failed`, with its `message`, to the App's `Settled` condition (see [App API](api_app.md)). Name new failure reasons so App consumers can read them directly.

Deleting a `LimaVM` object triggers the finalizer to force-stop the running instance, delete the Lima instance from disk, and remove the template ConfigMap. It leaves the instance's `LimaDisk`s and their data alone. Users who want a graceful shutdown should stop the instance before deleting it.

#### Future: Grace Period Support

Similar to pod deletion, `LimaVM` deletion could honor `metadata.deletionGracePeriodSeconds`:

1. `rdd ctl delete limavm foo --grace-period=30` sets the grace period on the resource
2. The reconciler starts a graceful shutdown (similar to SIGTERM for containers)
3. After the grace period expires, the reconciler forces shutdown (similar to SIGKILL)
4. `--grace-period=0` would skip graceful shutdown entirely

A similar mechanism should apply to stopping instances via `spec.running = false`. An annotation like `lima.rancherdesktop.io/stopGracePeriod` could control how long to wait before forcing the stop.

The `rdd limavm` commands would support:
- `rdd limavm stop foo --force` - skip graceful shutdown (equivalent to `--grace-period=0`)
- `rdd limavm delete foo --force` - skip graceful shutdown before deletion
- `rdd limavm stop foo --grace-period=30` - wait up to 30 seconds before forcing
- `rdd limavm delete foo --grace-period=30` - wait up to 30 seconds before forcing deletion

Currently, the reconciler force-stops the instance on deletion. Graceful shutdown on delete could be added via the grace period mechanism described above.

### LimaVM Component Interactions

```mermaid
sequenceDiagram
    participant User
    participant MW as Mutating Webhook
    participant VW as ConfigMap Validator
    participant R as Reconciler
    participant F as Finalizer
    participant Lima as Lima Instance

    User->>MW: Create LimaVM
    MW->>MW: Validate name uniqueness
    MW->>VW: Create template ConfigMap
    VW->>VW: Validate template YAML and its VM type
    MW->>MW: Add finalizer to LimaVM
    MW-->>User: LimaVM created

    R->>R: Set Created=Unknown
    R->>R: Set owner ref on ConfigMap
    R->>R: Set status.templateConfigMap
    R->>Lima: Create instance
    R->>R: Extract embedded image
    R->>Lima: Prepare (download, disks)
    R->>R: Set Created=True

    User->>R: Set spec.running=true
    R->>R: Set Running=False (Starting)
    R->>Lima: Launch hostagent + watcher
    Lima-->>R: Watcher: hostagent running
    R->>R: Set Running=True (Started)

    User->>R: Set spec.running=false
    R->>Lima: Stop
    R->>R: Set Running=False

    User->>R: Delete LimaVM
    R->>F: Run finalizer
    F->>Lima: Stop and delete
    F->>F: Delete owned ConfigMap
    F->>F: Remove finalizer
```

| Component | Responsibility | Hands off to |
|-----------|---------------|--------------|
| **Mutating Webhook** | Creates template ConfigMap, adds finalizer, validates name uniqueness | ConfigMap Validator |
| **ConfigMap Validator** | Validates template YAML, rejects `additionalDisks`, checks its VM type, arch and mount type against the host, blocks deletion of in-use templates | Reconciler |
| **Reconciler** | Sets owner reference, creates Lima instance, manages running state | Finalizer (on deletion) |
| **Finalizer** | Stops and deletes Lima instance, cleans up owned resources | — |

The mutating webhook creates the ConfigMap during admission, but cannot set an owner reference because Kubernetes has not yet assigned the LimaVM a UID. The reconciler sets the owner reference on its first run. This two-phase setup enables the finalizer to discover and clean up owned resources automatically.

A `.preparing` sentinel file marks preparation in progress. If a reconcile fails after creating the instance but before updating the status, the next reconcile detects the sentinel and cleans up the incomplete instance.

A watcher goroutine monitors each hostagent process. If the hostagent crashes, the watcher detects the exit and triggers a reconcile, which restarts the instance. If the control plane itself crashes, the reconciler detects orphaned hostagents (running without a watcher) on restart, sends SIGTERM to allow a graceful shutdown, falls back to SIGKILL after 30 seconds, and starts fresh. See [Running State Lifecycle](#running-state-lifecycle) for details.

### Running State Lifecycle

The reconciler manages the hostagent process for each `LimaVM`. A watcher goroutine monitors the hostagent and triggers reconciles on state changes. The reconciler reads the watcher's in-memory phase and writes Kubernetes conditions — the watcher never writes conditions directly.

#### Normal Start

The user sets `spec.running=true`. The reconciler launches a hostagent and starts a watcher goroutine that tails the hostagent's event stream.

```mermaid
sequenceDiagram
    participant U as User
    participant R as Reconciler
    participant W as Watcher
    participant HA as Hostagent

    U->>R: Set spec.running=true
    R->>R: Set Running=False/Starting
    R->>HA: Start hostagent process
    R->>W: Start watcher goroutine
    HA-->>W: Event: SSH port ready
    HA-->>W: Event: Running=true
    W->>R: Enqueue reconcile (phase=Running)
    R->>R: Increment restartCount + Set Running=True/Started
```

#### Normal Stop

The user sets `spec.running=false`. The reconciler stops the hostagent gracefully (SIGINT with 30-second timeout) and cleans up the watcher.

```mermaid
sequenceDiagram
    participant U as User
    participant R as Reconciler
    participant W as Watcher
    participant HA as Hostagent

    U->>R: Set spec.running=false
    R->>HA: StopGracefully (SIGINT)
    HA-->>W: Event: Exiting
    HA->>HA: Exit
    R->>W: Stop watcher
    R->>R: Set Running=False/Stopped
```

#### Crash Recovery

The hostagent crashes (killed or exits unexpectedly). The watcher detects the process exit via `haCmd.Wait()` and triggers a reconcile. The reconciler restarts the instance.

```mermaid
sequenceDiagram
    participant R as Reconciler
    participant W as Watcher
    participant HA as Hostagent

    HA->>HA: Crash (SIGKILL, panic, etc.)
    W->>W: haCmd.Wait() returns
    W->>W: Set phase=Stopped
    W->>R: Enqueue reconcile
    R->>R: Set Running=False/Starting
    R->>HA: Start new hostagent
    R->>W: Start new watcher
    HA-->>W: Event: Running=true
    W->>R: Enqueue reconcile (phase=Running)
    R->>R: Increment restartCount + Set Running=True/Started
```

#### Orphan Recovery (Control Plane Restart)

The control plane crashes. Hostagents survive (own process group). On restart, the reconciler has no watcher state. It detects orphaned hostagents via `store.Inspect()`, sends SIGTERM to allow a graceful shutdown (falling back to SIGKILL after 30 seconds), and starts fresh with a watcher.

```mermaid
sequenceDiagram
    participant R as Reconciler
    participant W as Watcher
    participant HA as Hostagent
    participant S as store.Inspect

    Note over R: Control plane restarts (no watcher state)
    R->>S: Inspect instance
    S-->>R: Status=Running (orphaned hostagent)
    R->>HA: Kill orphaned hostagent (SIGTERM→SIGKILL)
    R->>R: Requeue
    R->>S: Inspect instance
    S-->>R: Status=Stopped
    R->>R: Set Running=False/Starting
    R->>HA: Start new hostagent
    R->>W: Start new watcher
    HA-->>W: Event: Running=true
    W->>R: Enqueue reconcile (phase=Running)
    R->>R: Increment restartCount + Set Running=True/Started
```

#### Restart

The user (or CLI) sets the `restartRequested` annotation. The reconciler translates it to `status.restartNeeded` in two cycles (status first, then annotation removal), stops the instance, and lets the normal start logic bring it back up.

```mermaid
sequenceDiagram
    participant U as User
    participant R as Reconciler
    participant W as Watcher
    participant HA as Hostagent

    U->>R: Set restartRequested annotation
    R->>R: Set status.restartNeeded=true
    R->>R: Remove annotation
    R->>HA: StopGracefully (SIGINT)
    R->>W: Stop watcher
    R->>R: Clear restartNeeded + Set Running=False/Stopped
    Note over R: Next reconcile: shouldRun && !isRunning
    R->>R: Set Running=False/Starting
    R->>HA: Start new hostagent
    R->>W: Start new watcher
    HA-->>W: Event: Running=true
    W->>R: Enqueue reconcile (phase=Running)
    R->>R: Increment restartCount + Set Running=True/Started
```

#### Graceful Shutdown

The control plane shuts down. Hostagents run in their own process groups so they survive the control plane's exit. This allows the shutdown runnable to send SIGINT and wait for each hostagent to flush data and exit cleanly. If a hostagent were killed with the service, it could lose unsaved state. The shutdown runnable sends SIGINT first; hostagents that do not exit within 30 seconds receive SIGKILL.

```mermaid
sequenceDiagram
    participant M as Manager
    participant SR as Shutdown Runnable
    participant W as Watcher
    participant HA as Hostagent

    M->>M: Context cancelled
    M->>SR: Run shutdown
    loop Each running hostagent
        SR->>HA: SIGINT
        alt Exits within 30s
            HA->>HA: Graceful exit
        else Still alive after 30s
            SR->>HA: SIGKILL
        end
    end
    SR->>W: Cancel all watchers
```

## LimaDisk

> [!WARNING]
> Not implemented yet.

A `LimaDisk` resource is a disk that `LimaVM`s attach through `spec.disks`. The disk keeps its data when a VM that uses it is deleted, so it can hold data that must outlive the VM, such as the App VM's images, containers and volumes.

`LimaDisk` resources can be created in different namespaces, but the disk names must be unique across the whole `rdd` instance. The name is also the Lima disk name, and Lima keeps every disk in `$LIMA_HOME/_disks/<name>`. So the name must also be a valid Lima identifier, which is at most 76 characters long.

Windows isn't supported yet, because Lima's wsl2 driver ignores `additionalDisks`.

### Example `LimaDisk` object

```yaml
apiVersion: lima.rancherdesktop.io/v1alpha1
kind: LimaDisk
metadata:
  name: alpine-data
  namespace: default
spec:
  size: 20Gi
  fsType: btrfs
status:
  size: 20Gi
  format: raw
  inUseBy: alpine
  conditions:
  - type: Ready
    status: "True"
    reason: Created
    message: Disk created
```

- **spec.size**: The size of the disk, as a Kubernetes quantity. The default is `100Gi`, the size Lima gives a VM's root disk. The size is immutable for now, because growing a disk also means growing its filesystem in the guest. Lima's boot script does that only for `ext2`, `ext3`, `ext4` and `xfs`, and only when the guest has `growpart` and `resize2fs`.

- **spec.fsType**: The filesystem on the disk: `ext4` (the default), `xfs` or `btrfs`. When an instance boots with an unformatted disk, Lima formats it with `mkfs.<fsType>`, so the guest needs that tool. The field is immutable, because Lima formats a disk only once. A changed `fsType` wouldn't reformat the disk, and Lima would fail to mount it with the new type.

- **status.size** and **status.format**: The size and image format of the disk file, as reported by Lima. The controller creates a raw image.

- **status.inUseBy**: The Lima instance that holds the disk's lock, or empty when no instance does. The controller watches the `LimaVM`s that list the disk and refreshes this field when one of them starts or stops.

- **status.conditions**: Standard Kubernetes conditions tracking the LimaDisk state.

    | Type    | Status    | Reason         | Description                                                    |
    |---------|-----------|----------------|----------------------------------------------------------------|
    | `Ready` | `Unknown` | `Pending`      | Reconciler has seen the resource; disk not yet created         |
    | `Ready` | `True`    | `Created`      | Disk file exists                                               |
    | `Ready` | `False`   | `CreateFailed` | Disk creation failed (see `message`)                           |
    | `Ready` | `False`   | `Deleting`     | Deletion waits for `LimaVM`s to drop the disk and its lock     |

The reconciler creates the disk in a temporary directory, `$LIMA_HOME/_limadisk-<uid>`. It writes the `LimaDisk`'s UID to a `limadisk-uid` file in that directory and creates `datadisk` as a raw image of `spec.size`. Then it renames the directory to `_disks/<name>`. Because the rename is atomic, `_disks/<name>` either holds a complete disk or doesn't exist, and the reconciler never has to finish a half-created one. The temporary directory isn't inside `_disks`, because Lima lists every entry of `_disks` as a disk. Lima doesn't list the temporary directory as an instance either, because Lima's instance listing skips every `$LIMA_HOME` entry whose name starts with `_`. Before it creates a disk, the reconciler removes a leftover temporary directory from an earlier attempt.

If the controller stops after the rename but before it sets `Ready`, the reconciler later finds this `LimaDisk`'s UID in `_disks/<name>/limadisk-uid` and adopts the directory. When `_disks/<name>` lacks a `limadisk-uid` file, or the file holds another UID, the reconciler sets `CreateFailed`. So two `LimaDisk`s never share a disk file, even when `LimaDisk`s with the same name are created in two namespaces at the same moment and both pass the webhook's name check.

Lima's lock is a symlink, `_disks/<name>/in_use_by`, to the directory of the instance that uses the disk. Lima takes it when the instance starts and removes it when the instance stops. But a crashed hostagent or host leaves it behind, and so does rdd when it removes an instance directory left behind by an earlier run. rdd treats a lock as stale when the locking instance has neither a running hostagent nor a running VM driver. That includes an instance whose directory is gone. The `LimaVM` controller removes a stale lock before it starts an instance, and the `LimaDisk` controller does the same before it decides whether a disk is still in use.

Deleting a `LimaDisk` deletes its data. A finalizer keeps the object while any `LimaVM` in its namespace lists the disk in `spec.disks`, whether that `LimaVM` is running or stopped. It also keeps the object while an instance holds a lock that isn't stale. When a `LimaVM` drops the disk from `spec.disks` while its instance runs, the instance keeps the lock until the controller restarts it. After the last `LimaVM` drops the disk and the last instance releases its lock, the controller removes `_disks/<name>` and then the finalizer. Meanwhile, `Ready` stays `False` with reason `Deleting`, so a VM won't start with the disk. Kubernetes protects a PersistentVolumeClaim in use by a Pod in the same way.

Because a `LimaVM` doesn't own its disks, the creator of a disk decides how long it lives. The App, for example, owns its `LimaDisk` through an owner reference, and the App's finalizer deletes the disk after the App's `LimaVM` is gone.

## LimaNetwork

TBD

See [WSL2 Networking](networking.md) for how the opensuse distro gets network connectivity on Windows via a virtual L2 network over AF_VSOCK.
