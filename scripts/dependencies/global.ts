// Every global dependency whose version and checksums live in
// `dependencies.yaml`.  Imported by `scripts/rddepman.ts`.

import { Electron } from '@/scripts/dependencies/electron';
import * as tools from '@/scripts/dependencies/tools';
import { Wix } from '@/scripts/dependencies/wix';
import { VersionedDependency } from '@/scripts/lib/dependencies';

export const globalDependencies: VersionedDependency[] = [
  new tools.CheckSpelling(),
  new Electron(),
  new tools.DockerCLI(),
  new tools.DockerBuildx(),
  new tools.DockerCompose(),
  new tools.DockerProvidedCredHelper('dockerCredentialHelperSecretService'),
  new tools.DockerProvidedCredHelper('dockerCredentialHelperPass'),
  new tools.DockerProvidedCredHelper('dockerCredentialHelperOSXKeychain'),
  new tools.DockerProvidedCredHelper('dockerCredentialHelperWinCred'),
  new tools.ECRCredHelper(),
  new tools.Helm(),
  new Wix(),
];
