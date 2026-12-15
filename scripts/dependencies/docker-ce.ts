import crypto from 'crypto';

import * as openpgp from 'openpgp';
import semver from 'semver';

import { Nerdctl } from './nerdctl';

import {
  DependencyAsset,
  DownloadContext,
  downloadAndHash,
  GlobalDependency,
  GoArch,
  GUEST_DEP_VERSIONS_PATH,
  VersionedDependency,
} from '@/scripts/lib/dependencies';
import { getResource } from '@/scripts/lib/download';

const ARCHES: readonly GoArch[] = ['amd64', 'arm64'];

const REPOSITORY = 'https://download.docker.com/linux/debian';
const SUITE = 'trixie';
const COMPONENT = 'stable';

/** The fingerprint of Docker's Debian signing key; this is the trust anchor. */
export const DOCKER_KEY_FINGERPRINT = '9DC858229FC7DD38854AE2D88D81803C0EBFCD88';

/** One stanza of a Debian `Packages` index. */
export type PackageStanza = Record<string, string>;

/**
 * Checks the clearsigned `InRelease` against Docker's signing key and returns
 * the signed text.  The key must have the pinned fingerprint, so a swapped key
 * file fails here instead of vouching for its own signature.
 */
export async function verifyInRelease(inRelease: string, armoredKey: string, fingerprint = DOCKER_KEY_FINGERPRINT): Promise<string> {
  const key = await openpgp.readKey({ armoredKey });

  if (key.getFingerprint().toUpperCase() !== fingerprint) {
    throw new Error(`Docker's signing key has fingerprint ${ key.getFingerprint() }, expected ${ fingerprint }`);
  }

  const message = await openpgp.readCleartextMessage({ cleartextMessage: inRelease });
  const { signatures } = await openpgp.verify({ message, verificationKeys: key });

  if (signatures.length === 0) {
    throw new Error('InRelease carries no signature');
  }
  // Every signature must verify; verified rejects when it does not.
  await Promise.all(signatures.map(signature => signature.verified));

  return message.getText();
}

/**
 * Reads the sha256 section of a signed `InRelease` and returns a map from the
 * index's path, relative to the suite, to its sha256 and size.
 */
export function parseInReleaseSha256(text: string): Record<string, { sha256: string, size: number }> {
  const result: Record<string, { sha256: string, size: number }> = {};
  let inSection = false;

  for (const line of text.split(/\r?\n/)) {
    if (/^\S/.test(line)) {
      inSection = line === 'SHA256:';
      continue;
    }
    const match = inSection ? /^\s+([0-9a-f]{64})\s+(\d+)\s+(\S+)\s*$/.exec(line) : null;

    if (match) {
      result[match[3]] = { sha256: match[1], size: Number(match[2]) };
    }
  }

  return result;
}

/** Parses a Debian `Packages` index; continuation lines are not needed here. */
export function parsePackages(text: string): PackageStanza[] {
  return text.split(/\r?\n\r?\n/).flatMap((block) => {
    const stanza: PackageStanza = {};

    for (const line of block.split(/\r?\n/)) {
      const match = /^([A-Za-z0-9-]+):\s*(.*)$/.exec(line);

      if (match) {
        stanza[match[1]] = match[2];
      }
    }

    return stanza.Package ? [stanza] : [];
  });
}

/**
 * Picks the docker-ce stanza for each release.  The Debian version looks like
 * `5:29.9.3-1~debian.13~trixie`; the release is the part between the epoch and
 * the packaging revision.  A later packaging revision of a release wins.
 */
export function dockerCEReleases(stanzas: PackageStanza[]): Map<string, PackageStanza> {
  const releases = new Map<string, { revision: number, stanza: PackageStanza }>();

  for (const stanza of stanzas) {
    const match = stanza.Package === 'docker-ce'
      ? /^\d+:(\d+\.\d+\.\d+)-(\d+)~debian\.\d+~/.exec(stanza.Version ?? '')
      : null;

    if (!match) {
      continue;
    }
    const revision = Number(match[2]);
    const existing = releases.get(match[1]);

    if (!existing || existing.revision < revision) {
      releases.set(match[1], { revision, stanza });
    }
  }

  return new Map([...releases].map(([version, { stanza }]) => [version, stanza]));
}

/**
 * Reads the containerd version that nerdctl's `Dockerfile` bundles into
 * nerdctl-full, from its first `ARG CONTAINERD_VERSION=` line.  The value looks
 * like `v2.1.1@sha1:...`.
 */
export function parseContainerdVersion(dockerfile: string): string {
  const match = /^ARG CONTAINERD_VERSION=v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.]+)?)/m.exec(dockerfile);

  if (!match) {
    throw new Error('nerdctl\'s Dockerfile has no ARG CONTAINERD_VERSION with a version');
  }

  return match[1];
}

/**
 * The oldest containerd that a docker-ce stanza accepts, from its
 * `Depends: containerd.io (>= X)`, or null when it sets no minimum.  A
 * constraint in any other form throws, because guessing could let through a
 * dockerd that the guest's containerd cannot serve.
 */
export function containerdMinimum(stanza: PackageStanza): string | null {
  const entries = (stanza.Depends ?? '').split(',').map(entry => entry.trim()).filter(entry => /^containerd\.io\b/.test(entry));

  if (entries.length === 0) {
    return null;
  }
  if (entries.length > 1) {
    throw new Error(`docker-ce ${ stanza.Version } has several containerd.io dependencies: ${ entries.join(', ') }`);
  }
  const match = /^containerd\.io(?:\s*\(>=\s*(\d+\.\d+\.\d+)[^)\s]*\s*\))?$/.exec(entries[0]);

  if (!match) {
    throw new Error(`docker-ce ${ stanza.Version } has a containerd.io dependency that is not a ">=" minimum: ${ entries[0] }`);
  }

  return match[1] ?? null;
}

/**
 * The docker-ce package from Docker's Debian repository, which supplies dockerd
 * to the guest.  rddepman verifies the repository's `InRelease` against
 * Docker's signing key and reads the deb's URL and sha256 out of the `Packages`
 * index it vouches for.  Nothing is installed on the host.
 *
 * Docker freezes a distro's repository when that distro reaches end of life,
 * so `SUITE` has to move to the next Debian suite before trixie freezes.
 *
 * The guest runs the containerd from nerdctl-full, not Docker's `containerd.io`,
 * and each docker-ce release declares a minimum `containerd.io`.  So
 * `getAvailableVersions` leaves out releases that need a newer containerd than
 * the pinned nerdctl bundles.  If the pinned docker-ce falls out of that set,
 * `canUpgrade` fails, which flags a nerdctl downgrade.
 */
export class DockerCE extends GlobalDependency(VersionedDependency) {
  readonly name = 'docker-ce';
  readonly manifestPath = GUEST_DEP_VERSIONS_PATH;
  /** The required fingerprint of the key that signs `InRelease`. */
  readonly signingKeyFingerprint: string = DOCKER_KEY_FINGERPRINT;

  download(_context: DownloadContext): Promise<void> {
    return Promise.reject(new Error('docker-ce is a guest-only dependency and is not installed by postinstall'));
  }

  /** The verified `Packages` stanzas of docker-ce for one architecture. */
  private async releases(arch: GoArch): Promise<Map<string, PackageStanza>> {
    const suiteURL = `${ REPOSITORY }/dists/${ SUITE }`;
    const [inRelease, armoredKey] = await Promise.all([
      getResource(`${ suiteURL }/InRelease`),
      getResource(`${ REPOSITORY }/gpg`),
    ]);
    const index = `${ COMPONENT }/binary-${ arch }/Packages`;
    const expected = parseInReleaseSha256(await verifyInRelease(inRelease, armoredKey, this.signingKeyFingerprint))[index];

    if (!expected) {
      throw new Error(`InRelease does not list ${ index }`);
    }

    const packages = await getResource(`${ suiteURL }/${ index }`);
    const actual = crypto.createHash('sha256').update(packages).digest('hex');

    if (actual !== expected.sha256) {
      throw new Error(`${ index } has sha256 ${ actual }, but InRelease lists ${ expected.sha256 }`);
    }

    return dockerCEReleases(parsePackages(packages));
  }

  /** The containerd version in the pinned nerdctl-full, read from nerdctl's Dockerfile at the pinned tag. */
  private async bundledContainerdVersion(): Promise<string> {
    const nerdctlVersion = await new Nerdctl().currentVersion;

    return parseContainerdVersion(await getResource(`https://raw.githubusercontent.com/containerd/nerdctl/v${ nerdctlVersion }/Dockerfile`));
  }

  async getAvailableVersions(): Promise<string[]> {
    const [containerd, perArch] = await Promise.all([
      this.bundledContainerdVersion(),
      Promise.all(ARCHES.map(arch => this.releases(arch))),
    ]);
    const supported = (stanza: PackageStanza) => {
      const minimum = containerdMinimum(stanza);

      return minimum === null || semver.gte(containerd, minimum);
    };

    // A release missing for one architecture would leave the other with a
    // version it cannot install, so offer only what both have.
    return [...perArch[0].keys()].filter(version => perArch.every(releases => releases.has(version) && supported(releases.get(version)!)));
  }

  async getAssets(version: string): Promise<DependencyAsset[]> {
    return await Promise.all(ARCHES.map(async(arch) => {
      const stanza = (await this.releases(arch)).get(version);

      if (!stanza?.Filename || !/^[0-9a-f]{64}$/.test(stanza.SHA256 ?? '')) {
        throw new Error(`No docker-ce ${ version } for ${ arch } in the ${ SUITE } repository`);
      }
      const url = `${ REPOSITORY }/${ stanza.Filename }`;
      const checksum = await downloadAndHash(url, { verify: { algorithm: 'sha256', expected: stanza.SHA256 } });

      return {
        platform: 'linux' as const, arch, url, checksum, filename: 'docker-ce.deb',
      };
    }));
  }
}
