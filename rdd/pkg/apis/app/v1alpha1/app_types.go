// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AppKind is the Kind string for App resources.
const AppKind = "App"

// AppNamespace is the namespace of the App's namespaced resources, such as its
// LimaVM and ConfigMaps, the container engine's mirror resources and the
// requests to the engine.
const AppNamespace = "rancher-desktop"

// EngineControllerName is the registry name of the engine controller.
// Both the engine controller's own registration and the App reconciler's
// discovery query reference this constant so they cannot drift.
const EngineControllerName = "engine"

// KubernetesControllerName is the registry name of the Kubernetes context controller.
const KubernetesControllerName = "kubernetes"

// PathManagementControllerName is the registry name of the PATH management controller.
const PathManagementControllerName = "path-management"

// App condition types.
//
// Load-bearing invariant: every condition written to App status must stamp
// ObservedGeneration with the App's generation. `rdd set` filters conditions
// by generation, both to wait on a fresh Settled and to report reconcile
// progress, so an unstamped condition reads as stale and never appears.
const (
	// AppConditionCreated mirrors the LimaVM Created condition. While the
	// App controller cannot create the LimaVM, for example because admission
	// denies its template, there is no condition to mirror, so the App
	// controller sets this one False with reason AppCreatedReasonCreateFailed.
	AppConditionCreated = "Created"

	// AppConditionRunning mirrors the LimaVM Running condition: True
	// means the Lima guest has finished booting and SSH is reachable.
	// It says nothing about the container engine socket; consumers
	// that depend on the engine must also check
	// AppConditionContainerEngineReady.
	AppConditionRunning = "Running"

	// AppConditionContainerEngineReady goes True once the engine
	// controller has connected to the container engine socket and
	// completed its initial full sync of Container, Image, and Volume
	// mirrors. The engine controller stamps the App's generation into
	// ObservedGeneration, so `rdd set` can distinguish a stale True
	// from a fresh one.
	AppConditionContainerEngineReady = "ContainerEngineReady"

	// AppConditionKubernetesReady goes True once the k3s API server answers,
	// the node is Ready, and the rancher-desktop-{instance} context is
	// merged into ~/.kube/config. Workload-level readiness (coredns,
	// traefik) is not gated; consumers that need it wait for those
	// Deployments themselves. The condition is only meaningful when
	// spec.kubernetes.enabled is true; when Kubernetes is disabled the
	// condition is absent or False with reason NotApplicable.
	AppConditionKubernetesReady = "KubernetesReady"

	// AppConditionSettled reports whether the reconcile chain has
	// fully caught up with the current spec: observed generations on
	// the feeding conditions match the App's generation, and the VM,
	// engine, and (when spec.kubernetes.enabled is true) Kubernetes
	// have reached a stable state for the desired config. A spec
	// change forces Settled to False; once the chain quiesces, the
	// App reconciler flips it back to True. `rdd set` waits on this
	// condition.
	AppConditionSettled = "Settled"

	// AppConditionPathManagementReady goes True once the PATH management
	// controller has applied spec.application.addPath for the current
	// generation: the bin directory is present in (front/back) or absent from
	// (manual) the user's shell startup files and, on Windows, the user
	// Environment. It stamps the App's generation into ObservedGeneration; a
	// failed edit sets it False with reason Failed, so Settled and `rdd set`
	// can observe the failure instead of reporting success.
	AppConditionPathManagementReady = "PathManagementReady"
)

// Reasons for the Settled condition. Consumers branch on these
// values. The App reconciler also forwards the reason of the Running,
// ContainerEngineReady, KubernetesReady or PathManagementReady
// condition that holds Settled back, and sets
// AppCreatedReasonCreateFailed when it can't create the LimaVM (see
// api_app.md).
const (
	// AppSettledReasonSettled means the App has reached the desired state.
	AppSettledReasonSettled = "Settled"

	// AppSettledReasonWaitingForLimaVM means LimaVM has not yet reported a Running condition.
	AppSettledReasonWaitingForLimaVM = "WaitingForLimaVM"

	// AppSettledReasonWaitingForEngine means the engine controller has not yet written ContainerEngineReady.
	AppSettledReasonWaitingForEngine = "WaitingForEngine"

	// AppSettledReasonEngineStale means the engine controller has not yet observed the current generation.
	AppSettledReasonEngineStale = "EngineStale"

	// AppSettledReasonWaitingForKubernetes means the Kubernetes controller has not yet written KubernetesReady.
	AppSettledReasonWaitingForKubernetes = "WaitingForKubernetes"

	// AppSettledReasonKubernetesStale means the Kubernetes controller has not yet observed the current generation.
	AppSettledReasonKubernetesStale = "KubernetesStale"

	// AppSettledReasonApplyingTemplate means the LimaVM's lima.yaml doesn't
	// hold the current template yet, or an instance started from an older
	// template is still running, so a spec change that rewrote the template
	// is not yet in effect.
	AppSettledReasonApplyingTemplate = "ApplyingTemplate"

	// AppSettledReasonWaitingForPathManagement means the PATH management
	// controller has not yet written PathManagementReady.
	AppSettledReasonWaitingForPathManagement = "WaitingForPathManagement"

	// AppSettledReasonPathManagementStale means the PATH management controller
	// has not yet observed the current generation.
	AppSettledReasonPathManagementStale = "PathManagementStale"

	// AppSettledReasonReconcileFailed means the App controller hit an error
	// before it could compute Settled; see the message for the error. The
	// controller retries with backoff.
	AppSettledReasonReconcileFailed = "ReconcileFailed"
)

// Reasons for the PathManagementReady condition.
const (
	// PathManagementReasonApplied means spec.application.addPath was applied
	// for the current generation.
	PathManagementReasonApplied = "Applied"

	// PathManagementReasonFailed means applying spec.application.addPath
	// failed with a transient error (I/O, permissions, a full disk); the
	// message carries the underlying error. It's repairable, so the reconciler
	// keeps retrying and it gates Settled until it clears.
	PathManagementReasonFailed = "Failed"

	// PathManagementReasonMalformed means a startup file was hand-edited into a
	// state we can't parse (an unbalanced marker: a start with no matching end, an
	// end with no open start, or a start nested inside another), so the
	// block can't be removed, or docker/cli can't parse ~/.docker/config.json, so
	// our cliPluginsExtraDirs entry can't be. Only the user can fix the file, so
	// unlike Failed it's permanent: it doesn't gate Settled under manual (which
	// would wedge it forever) and doesn't block App deletion.
	PathManagementReasonMalformed = "Malformed"
)

// Reasons for the KubernetesReady condition.
const (
	// AppKubernetesReasonReady means the API server answers, the node is
	// Ready, and the kubeconfig context is merged into ~/.kube/config.
	AppKubernetesReasonReady = "Ready"

	// AppKubernetesReasonNotApplicable means spec.kubernetes.enabled is false;
	// the condition is set to False with this reason so consumers can
	// distinguish "disabled" from "still starting".
	AppKubernetesReasonNotApplicable = "NotApplicable"

	// AppKubernetesReasonNotRunning means the VM is not running, so k3s
	// cannot be healthy.
	AppKubernetesReasonNotRunning = "NotRunning"

	// AppKubernetesReasonProbing means the controller is still waiting for
	// the k3s API server to respond.
	AppKubernetesReasonProbing = "Probing"

	// AppKubernetesReasonWaitingForNode means the API server answers but no
	// node has reached Ready, so the cluster cannot schedule a workload.
	AppKubernetesReasonWaitingForNode = "WaitingForNode"

	// AppKubernetesReasonMergeFailed means the k3s API server is reachable
	// but merging the instance kubeconfig into ~/.kube/config failed.
	AppKubernetesReasonMergeFailed = "MergeFailed"
)

const (
	// EngineReasonStopped is set on ContainerEngineReady when the engine has
	// stopped and all mirror resources have been cleaned up.
	EngineReasonStopped = "Stopped"

	// EngineReasonConnected is set on ContainerEngineReady when the engine is
	// running and mirror resources are in sync.
	EngineReasonConnected = "Connected"

	// EngineReasonConnectFailed is set on ContainerEngineReady when the engine
	// reconciler could not connect to the Docker daemon.
	EngineReasonConnectFailed = "ConnectFailed"
)

// Reasons for the Created condition that the App controller sets itself.
// The App copies every other Created reason from the LimaVM.
const (
	// AppCreatedReasonCreateFailed means the App controller could not create
	// the LimaVM; see the message for the error.
	AppCreatedReasonCreateFailed = "CreateFailed"
)

// VirtualMachineSpec defines the resource allocation for the Lima VM.
type VirtualMachineSpec struct {
	// cpus is the number of vCPUs to allocate to the VM.
	// Must be no greater than the number of CPUs on the host.
	// When unset (0), the admission controller fills in the default count.
	// +optional
	CPUs int `json:"cpus,omitempty"`
	// memory is the amount of RAM to allocate to the VM, as a Kubernetes
	// resource quantity (e.g. "4Gi", "2048Mi"). Must be at least 2Gi and no
	// greater than the total memory on the host. When unset, the admission
	// controller fills in the default amount.
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`
	// vmType selects the hypervisor that runs the VM. When unset, rdd uses
	// vz on macOS, qemu on Linux, and wsl2 on Windows. When an App is created
	// or this field changes, the App webhook rejects a type set here that
	// this host cannot run, but it doesn't check the default.
	// +kubebuilder:validation:Enum=vz;qemu;krunkit;wsl2
	// +optional
	VMType string `json:"vmType,omitempty"`
	// mountType selects how host directories are shared into the VM. When
	// unset, rdd uses the VM type's default: virtiofs for vz and krunkit, 9p
	// for qemu (reverse-sshfs on Windows), and wsl2 for wsl2. The App webhook
	// rejects a mount type that the VM type does not accept.
	// +kubebuilder:validation:Enum=virtiofs;9p;reverse-sshfs;wsl2
	// +optional
	MountType string `json:"mountType,omitempty"`
}

// VirtualMachineStatus reports the VM type and mount type set in the VM's
// template.
type VirtualMachineStatus struct {
	// vmType is the hypervisor set in the VM's template.
	VMType string `json:"vmType"`
	// mountType is the mount type set in the VM's template.
	// +optional
	MountType string `json:"mountType,omitempty"`
}

// ContainerEngineSpec defines the desired container engine configuration.
type ContainerEngineSpec struct {
	// name specifies the container engine to use.
	// Valid values are "moby" (Docker-compatible) and "containerd".
	// +kubebuilder:validation:Enum=moby;containerd
	// +kubebuilder:default=moby
	Name string `json:"name"`
}

// KubernetesSpec defines the desired Kubernetes configuration.
type KubernetesSpec struct {
	// enabled specifies whether Kubernetes should be enabled in the VM.
	Enabled bool `json:"enabled"`
	// version is the Kubernetes version to use (e.g. "1.32.2").
	// +optional
	Version string `json:"version,omitempty"`
}

// ApplicationSpec defines settings for the Rancher Desktop App (the Electron
// frontend).  RDD generally does not do anything with these.
type ApplicationSpec struct {
	// updates specifies application update settings.
	// +optional
	// +kubebuilder:default={enabled:true}
	Updates ApplicationUpdatesSpec `json:"updates,omitempty"`
	// addPath controls whether and where the Rancher Desktop bin directory
	// (~/.rd<suffix>/bin) is added to the user's PATH, by editing their shell
	// startup files (Unix) or the user Environment (Windows):
	//   - "front":  prepend, so the bin directory wins   (bin:$PATH)
	//   - "back":   append,  so existing PATH entries win ($PATH:bin)
	//   - "manual": leave PATH alone; remove any lines a previous front/back added.
	//               This is the default value.
	//
	// On Windows the user Environment Path is a plain semicolon-separated list
	// with nowhere to fence our entry, so under "manual" we can't tell an entry
	// we added from one the user typed. We instead keep a marker file in the
	// instance directory that records that rdd added the bin directory: "front"
	// and "back" write it before editing Path, and "manual" removes the bin
	// directory from any position only when that marker is present, then deletes
	// it. Without the marker — an entry the user added themselves — "manual"
	// leaves Path alone wherever they put it. Unix files use start/end markers, so
	// only our own block is touched regardless of position.
	//
	// addPath also drives the docker CLI plugins directory
	// (~/.rd<suffix>/docker-cli-plugins): front/back register it in
	// cliPluginsExtraDirs in ~/.docker/config.json so `docker` finds the bundled
	// plugins, and manual removes it, guarded by its own marker file. This happens
	// on every platform, since Docker never finds plugins via PATH. Docker searches
	// every cliPluginsExtraDirs entry before ~/.docker/cli-plugins, so even under
	// "back" the bundled plugins win over the user's own copies there; "back"
	// yields only to other tools' cliPluginsExtraDirs entries.
	// +optional
	// +kubebuilder:validation:Enum=front;back;manual
	// +kubebuilder:default=manual
	AddPath AddPathStrategy `json:"addPath,omitempty"`
	// locale is the language/locale to use for the Rancher Desktop App.
	// +optional
	// +kubebuilder:default="en-us"
	Locale string `json:"locale,omitempty"`
}

// AddPathStrategy selects whether and where the Rancher Desktop bin directory is
// added to the user's PATH.
type AddPathStrategy string

const (
	// AddPathFront prepends the bin directory (bin:$PATH).
	AddPathFront AddPathStrategy = "front"
	// AddPathBack appends the bin directory ($PATH:bin).
	AddPathBack AddPathStrategy = "back"
	// AddPathManual leaves PATH unmanaged.  This is the default value.
	AddPathManual AddPathStrategy = "manual"
)

// IsAdding reports whether the strategy adds the bin directory to PATH, i.e.
// "front" or "back". "manual" leaves PATH alone.
func (s AddPathStrategy) IsAdding() bool {
	return s == AddPathFront || s == AddPathBack
}

// ApplicationUpdatesSpec defines settings for the Rancher Desktop App's update
// mechanism.  RDD generally does not do anything with these.
type ApplicationUpdatesSpec struct {
	// enabled specifies whether the application should check for updates.
	// +optional
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled,omitempty"`
}

// AppSpec defines the desired state of App.
type AppSpec struct {
	// running specifies whether the VM should be running.
	Running bool `json:"running"`
	// containerEngine specifies the container engine configuration.
	// +optional
	// +kubebuilder:default={name:"moby"}
	ContainerEngine ContainerEngineSpec `json:"containerEngine,omitempty"`
	// kubernetes specifies the Kubernetes configuration.
	// +optional
	Kubernetes KubernetesSpec `json:"kubernetes,omitempty"`
	// virtualMachine specifies the VM resource allocation (CPUs and memory).
	// +optional
	VirtualMachine VirtualMachineSpec `json:"virtualMachine,omitempty"`
	// application specifies the settings for the Rancher Desktop Electron frontend.
	// +optional
	// +kubebuilder:default={updates:{enabled:true}}
	Application ApplicationSpec `json:"application,omitempty"`
}

// AppStatus defines the observed state of App.
type AppStatus struct {
	// kubernetesPort is the intended port for the Kubernetes API server.
	// AppReconciler calls ResolvePort to find a free port, closes the
	// listener, then persists this value. Lima's identity port-forward rule
	// (guestPortRange:[1,65535] → hostPortRange:[0,0]) later binds the same
	// port on the host.
	//
	// The window between ResolvePort releasing the port and Lima binding it
	// spans VM boot, provisioning, and k3s install — minutes on a cold
	// start. If another process claims the port during that window, Lima
	// logs "failed to set up forwarding tcp port" and kubectl gets
	// connection refused; the LimaVM still reports Running. A future
	// improvement would keep the listener open until Lima is ready to bind,
	// or read the bound host port from Lima state instead of storing an
	// intent.
	// +optional
	KubernetesPort int `json:"kubernetesPort,omitempty"`
	// supportsNamespaces reports whether the selected container engine
	// scopes containers and images into namespaces: true for containerd,
	// false for moby. The engine controller writes it together with the
	// ContainerEngineReady condition; the field is absent until that
	// first write, so absence means unknown.
	// +optional
	SupportsNamespaces *bool `json:"supportsNamespaces,omitempty"`
	// virtualMachine reports the VM type and mount type set in the VM's
	// template, with rdd's defaults filled in for unset spec fields. The App
	// controller writes it once the LimaVM has applied the current template,
	// and the field is absent until then.
	// +optional
	VirtualMachine *VirtualMachineStatus `json:"virtualMachine,omitempty"`
	// conditions represent the current state of the App resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,path=apps,categories="all"
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'app'",message="App resource must be named 'app'"

// App is the Schema for the apps API.
// This is a cluster-scoped singleton resource - only one instance named 'app' is allowed.
type App struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AppSpec   `json:"spec,omitempty"`
	Status AppStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// AppList contains a list of App.
type AppList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []App `json:"items"`
}

func init() {
	registerTypes(&App{}, &AppList{})
}

// GetResourceNamespace implements the base.ResourceNamespace interface.
func (a *App) GetResourceNamespace() string {
	return AppNamespace
}
