import { NODE } from '@shell/config/types';
import Cluster from '@shell/models/management.cattle.io.cluster';

// Steve's stand-in for the local cluster has status.version, not the
// status.info that Rancher's own controllers populate.
export default class LocalCluster extends Cluster {
  get statusInfo() {
    // When Rancher runs in this cluster, its controllers fill status.info.
    // But status.version then has an empty platform, so the version branch
    // below wouldn't show the architecture.
    if (this.status?.info) {
      return this.status.info;
    }

    const version = this.status?.version;

    if (version) {
      return {
        kubernetesVersion: version.gitVersion,
        arch:              version.platform?.split('/')[1],
      };
    }

    // When a user registers this cluster with Rancher, Rancher's cluster agent
    // creates its own local Cluster, which replaces the stand-in. That Cluster
    // has neither status.version nor status.info. Rancher Desktop's cluster has
    // a single node, so take the version and architecture from that node.
    // The version and architecture appear only in a view that has loaded the
    // nodes, such as the cluster overview. Other views show a dash for both.
    //
    // cluster/all logs a warning for a type that isn't registered yet, and
    // registers it.
    const nodes = this.$rootGetters['cluster/typeRegistered'](NODE) ? this.$rootGetters['cluster/all'](NODE) : [];
    const nodeInfo = nodes[0]?.status?.nodeInfo;

    return {
      kubernetesVersion: nodeInfo?.kubeletVersion,
      arch:              nodeInfo?.architecture,
    };
  }
}
