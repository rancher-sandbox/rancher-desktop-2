# SPDX-License-Identifier: Apache-2.0
# SPDX-FileCopyrightText: SUSE LLC
# SPDX-FileCopyrightText: The Rancher Desktop Authors

# Builds the Cluster Explorer dashboard and stages it for rdd to embed.
# README.md says why the build runs inside Rancher's dashboard tree.

# Rancher pairs this tag's shell with the steve version in rancher/rancher's
# go.mod at the same tag, so rdd/go.mod pins that version. A new tag also
# needs a new SHELL_COMMIT with our shell fixes on top of it.
RANCHER_TAG := v2.16.0
# This commit on rancher-sandbox/dashboard's i18n-fixes-2.16 branch is
# RANCHER_TAG plus our shell fixes. We pin the commit because a branch archive
# does not have a stable checksum. A new pin also needs SHELL_SHA256 set to
# the new archive's checksum, or `make` stops at the check. Also tag the new
# commit rd2-shell-<its first 10 hex digits> on rancher-sandbox/dashboard, so
# GitHub keeps serving its archive after the branch is rewritten.
#
# Two settings in pkg/rancher-deskboard/index.ts depend on our shell fixes.
# index.ts sets tableViews: true, but a shell without "Add a tableViews
# option for standalone products" ignores the option, so Cluster Explorer's
# lists go back to the classic tables. index.ts also sets the vendor name,
# but a shell without "Keep the vendor name in Rancher Desktop" changes it to
# Rancher's own name, such as "Rancher Community", once the user installs
# Rancher Manager in the cluster or registers the cluster with a Rancher
# server. The window title then starts with that name. Keep both commits on
# top of each new tag until rancher/dashboard has them.
#
# Before pinning a new commit, run `yarn test:ci` in a checkout of it. A new
# tag can add tests that expect the English text that our fixes translate.
#
# A new shell can add keys to its en-us.yaml, change their English or remove
# them. In each YAML file under pkg/rancher-deskboard/translations, translate
# the new and changed keys and delete the removed ones. To list them, run
# `git diff <old> <new> -- shell/assets/translations/en-us.yaml` with the old
# and new SHELL_COMMIT in a rancher-sandbox/dashboard checkout. But keep the
# typeLabel and nav.group keys that en-us lacks, even the ones that en-us just
# removed. They name types and groups that the shell would otherwise show in
# English. If en-us's typeLabel messages change their arguments, change the
# extra ones too.
SHELL_COMMIT := cbd0f9a2842035360a67980a6ef9753d52e20fbb
SHELL_SHA256 := f547a528b985e3fd16c39ceeb0dba466734441f0e91ebf2ea101161cebbf9374

# Rancher's yarn.lock is a Yarn 1 lockfile. Naming the version keeps Corepack
# from picking the Yarn 4 that the repo root's package.json names under
# devEngines. Corepack before 0.32 doesn't read devEngines, so with no
# packageManager field in any package.json it writes one for this version
# into the repo root's package.json. COREPACK_ENABLE_AUTO_PIN=0 turns that off.
YARN := COREPACK_ENABLE_AUTO_PIN=0 corepack yarn@1.22.22

ARCHIVE := rancher-dashboard.tar.gz
TREE := rancher-dashboard
OUTPUT := dist/embed
STAGED := ../rdd/pkg/steve/dashboard

all:
	curl --fail --location --silent --show-error --output $(ARCHIVE) \
		https://github.com/rancher-sandbox/dashboard/archive/$(SHELL_COMMIT).tar.gz
	echo "$(SHELL_SHA256)  $(ARCHIVE)" | shasum --algorithm 256 --check
	rm -rf $(TREE)
	mkdir -p $(TREE)
	tar --extract --gzip --file=$(ARCHIVE) --directory=$(TREE) --strip-components=1

	# The shell's build includes every plugin under the tree's pkg/ folder, so we
	# keep only rancher-components (the shell imports it) and add ours.
	find $(TREE)/pkg -mindepth 1 -maxdepth 1 ! -name rancher-components -exec rm -rf {} +
	cp -R pkg/rancher-deskboard $(TREE)/pkg/

	# --ignore-scripts keeps install scripts off, as the repo root's .yarnrc.yml
	# does for Yarn 4. Yarn 1 enforces engines fields. @achrinza/node-ipc, a Vue
	# CLI dependency, lists Node only up to 25, so --ignore-engines lets it install
	# on Node 26.
	cd $(TREE) && $(YARN) install --frozen-lockfile --ignore-scripts --ignore-engines

	# Rancher's package.json doesn't have a browserslist field, so Browserslist
	# would fall back to the repo root's list. That list targets Node 26, which is
	# too new for the Browserslist data in Rancher's lock. BROWSERSLIST=defaults
	# gives the build the same targets as Rancher's own build.
	cd $(TREE) && BROWSERSLIST=defaults RANCHER_ENV=desktop RESOURCE_BASE=http://127.0.0.1:6120 \
		OUTPUT_DIR=$(OUTPUT) COMMIT=$(RANCHER_TAG) DASHBOARD_VERSION=$(RANCHER_TAG) $(YARN) build
	find $(TREE)/$(OUTPUT) -name '*.map' -delete
	rm -rf $(STAGED)
	cp -R $(TREE)/$(OUTPUT) $(STAGED)
.PHONY: all
