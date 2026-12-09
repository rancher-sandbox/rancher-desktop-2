import {
  DependencyAsset,
  DownloadContext,
  downloadAndHash,
  GitHubDependency,
  GlobalDependency,
  GoArch,
  getOctokit,
  GUEST_DEP_VERSIONS_PATH,
} from '@/scripts/lib/dependencies';
import { getResource } from '@/scripts/lib/download';

const ARCHES: readonly GoArch[] = ['amd64', 'arm64'];

/**
 * The flannel CNI plugin, which nerdctl-full does not include.  The distro
 * overlay installs it next to the other plugins.  Releases are tagged like
 * `v1.10.0-flannel1`, while the tarball names carry only major.minor.
 */
export class FlannelCNI extends GlobalDependency(GitHubDependency) {
  readonly name = 'flannel-cni';
  readonly githubOwner = 'flannel-io';
  readonly githubRepo = 'cni-plugin';
  readonly manifestPath = GUEST_DEP_VERSIONS_PATH;

  download(_context: DownloadContext): Promise<void> {
    return Promise.reject(new Error('flannel-cni is a guest-only dependency and is not installed by postinstall'));
  }

  async getAssets(version: string): Promise<DependencyAsset[]> {
    // The tarball name carries a version that differs between releases, so
    // look it up in the release assets.
    const { data: release } = await getOctokit().rest.repos.getReleaseByTag({
      owner: this.githubOwner, repo: this.githubRepo, tag: this.versionToTagName(version),
    });

    return Promise.all(ARCHES.map(async(arch) => {
      const pattern = new RegExp(`^cni-plugin-flannel-linux-${ arch }-v[^/]+\\.tgz$`);
      const asset = release.assets.find(a => pattern.test(a.name));

      if (!asset) {
        throw new Error(`No flannel CNI plugin tarball for ${ arch } in release ${ release.tag_name }`);
      }
      const url = asset.browser_download_url;
      // The sidecar names a file that does not exist (v1.10..tgz), so take its hash alone.
      const expected = /^[0-9a-fA-F]{64}/.exec((await getResource(`${ url }.sha256`)).trim())?.[0].toLowerCase();
      const checksum = await downloadAndHash(url, { verify: { algorithm: 'sha256', expected } });

      return {
        platform: 'linux' as const, arch, url, checksum, filename: 'flannel-cni.tgz',
      };
    }));
  }
}
