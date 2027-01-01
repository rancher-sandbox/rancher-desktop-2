# SPDX-License-Identifier: Apache-2.0
# SPDX-FileCopyrightText: SUSE LLC
# SPDX-FileCopyrightText: The Rancher Desktop Authors
# SPDX-FileCopyrightText: The KCP Authors

# Delete the target of a recipe that fails, so make cannot take a truncated
# file for a good one. GNU make applies this to every target in the file;
# listing prerequisites does not narrow it.
.DELETE_ON_ERROR:

EXE := $(if $(shell sh -c 'command -v winver.exe'),.exe,)
KUBE_VERSION := $(shell go$(EXE) list -m -f '{{.Version}}' 'k8s.io/kubernetes')
KUBE_MAJOR_VERSION := $(shell echo $(KUBE_VERSION) | sed 's/v\([0-9]*\).*/\1/')
KUBE_MINOR_VERSION := $(shell echo $(KUBE_VERSION) | sed "s/v[0-9]*\.\([0-9]*\).*/\1/")
GIT_COMMIT ?= $(shell git$(EXE) rev-parse --short HEAD || echo 'local')
GIT_DIRTY ?= $(shell git$(EXE) diff --quiet && echo 'clean' || echo 'dirty')
GIT_VERSION ?= $(KUBE_VERSION)+rdd-$(shell git$(EXE) describe --tags --match='v*' --abbrev=14 "$(GIT_COMMIT)^{commit}" 2>/dev/null || echo v0.0.0-$(GIT_COMMIT))
RDD_VERSION ?= $(shell git$(EXE) describe --match 'v[0-9]*' --dirty='.m' --always --tags)
RDD_VERSION_TRIMMED := $(RDD_VERSION:v%=%)
# A replace (a Lima fork) has its own version; a directory replace does not.
LIMA_VERSION := $(shell go$(EXE) list -m -f '{{with .Replace}}{{or .Version $$.Version}}{{else}}{{.Version}}{{end}}' 'github.com/lima-vm/lima/v2')
# $(shell) ignores the exit status. When go list fails, the version comes out
# empty, and without these checks make would link the empty version into rdd
# and the controllers. go list has already printed why it failed.
ifeq ($(KUBE_VERSION),)
  $(error Cannot read the k8s.io/kubernetes module version)
endif
ifeq ($(LIMA_VERSION),)
  $(error Cannot read the github.com/lima-vm/lima/v2 module version)
endif
# SOURCE_DATE_EPOCH is currently only supported on Linux (GNU date).
BUILD_DATE := $(shell date -u $(if $(SOURCE_DATE_EPOCH),--date=@${SOURCE_DATE_EPOCH}) +'%Y-%m-%dT%H:%M:%SZ')
PACKAGE := github.com/rancher-sandbox/rancher-desktop-daemon
LDFLAGS := \
	-X k8s.io/client-go/pkg/version.gitCommit=${GIT_COMMIT} \
	-X k8s.io/client-go/pkg/version.gitTreeState=${GIT_DIRTY} \
	-X k8s.io/client-go/pkg/version.gitVersion=${GIT_VERSION} \
	-X k8s.io/client-go/pkg/version.gitMajor=${KUBE_MAJOR_VERSION} \
	-X k8s.io/client-go/pkg/version.gitMinor=${KUBE_MINOR_VERSION} \
	-X k8s.io/client-go/pkg/version.buildDate=${BUILD_DATE} \
	\
	-X k8s.io/component-base/version.gitCommit=${GIT_COMMIT} \
	-X k8s.io/component-base/version.gitTreeState=${GIT_DIRTY} \
	-X k8s.io/component-base/version.gitVersion=${GIT_VERSION} \
	-X k8s.io/component-base/version.gitMajor=${KUBE_MAJOR_VERSION} \
	-X k8s.io/component-base/version.gitMinor=${KUBE_MINOR_VERSION} \
	-X k8s.io/component-base/version.buildDate=${BUILD_DATE} \
	\
	-X $(PACKAGE)/pkg/version.Version=$(RDD_VERSION) \
	-X $(PACKAGE)/pkg/version.GitCommit=${GIT_COMMIT} \
	-X $(PACKAGE)/pkg/version.BuildDate=${BUILD_DATE} \
	-X github.com/lima-vm/lima/v2/pkg/version.Version=$(LIMA_VERSION) \
	-s -w

# Support for vendoring: if vendoring is enabled, this is set to `./vendor/`.
VENDOR_PREFIX := $(if $(filter -mod=vendor,$(GOFLAGS)),./vendor/,)

TAGS := sqlite_omit_load_extension
# CGO_CFLAGS is part of every cgo package's build cache key, so bin/rdd, test
# and lint-rdd all pass the same value. A target that left the flags out would
# recompile go-sqlite3 instead of reusing the others' build cache.
SQLITE_CFLAGS := -DSQLITE_ENABLE_DBSTAT_VTAB=1 -DSQLITE_USE_ALLOCA=1

# DISTRO_IMAGE is the guest distro image bin/rdd and bin/lima-controller embed
# under the with_distro tag. WSL2 imports a rootfs tarball, and Lima's other
# drivers boot a raw disk image.
#
# The build target is a GOOS or GOARCH set on the make command line, which GNU
# make 3.81 hides from $(shell), or else what `go env` reports. The recipes
# that build binaries pass the target to go explicitly, through WSLENV too, so
# bin/rdd and bin/lima-controller embed the image and guest agent staged for
# the target they are compiled for.
TARGET_OS := $(if $(filter command line,$(origin GOOS)),$(GOOS),$(shell go$(EXE) env GOOS))
TARGET_ARCH := $(if $(filter command line,$(origin GOARCH)),$(GOARCH),$(shell go$(EXE) env GOARCH))
HOST_OS := $(shell go$(EXE) env GOHOSTOS)
HOST_ARCH := $(shell go$(EXE) env GOHOSTARCH)
DISTRO_VARIANT := $(if $(filter windows,$(TARGET_OS)),tar,raw)
DISTRO_IMAGE := pkg/embedded/distro.$(DISTRO_VARIANT).xz

# The overlay applies only the entries for the profile it builds. The variant
# maps one to one onto kiwi's profiles, the wsl tarball and the raw image.
DISTRO_PROFILE := $(if $(filter windows,$(TARGET_OS)),wsl,raw)

# The overlay adds the binaries the distro stopped shipping once Rancher
# Desktop took them over. download-guest-deps stages the pristine distro and
# those downloads into OVERLAY_BUILD, and overlay/manifest.yaml says where each
# one goes in the guest.
OVERLAY_BUILD := overlay/build
PRISTINE_DISTRO := $(OVERLAY_BUILD)/distro.$(DISTRO_VARIANT).xz
WORKING_DISTRO := $(OVERLAY_BUILD)/distro.$(DISTRO_VARIANT)
MKCERT := $(OVERLAY_BUILD)/mkcert
NERDCTL_TARBALL := $(OVERLAY_BUILD)/nerdctl-full.tar.gz
NERDCTL_DIR := $(OVERLAY_BUILD)/nerdctl
NERDCTL_BIN_NAMES := buildctl buildkitd containerd containerd-shim-runc-v2 ctr nerdctl runc tini
CNI_PLUGIN_NAMES := bridge dhcp firewall host-local ipvlan loopback macvlan portmap tuning
NERDCTL_BINARIES := $(addprefix $(NERDCTL_DIR)/bin/,$(NERDCTL_BIN_NAMES)) \
	$(addprefix $(NERDCTL_DIR)/libexec/cni/,$(CNI_PLUGIN_NAMES))
DOCKER_DEB := $(OVERLAY_BUILD)/docker-ce.deb
DOCKER_DIR := $(OVERLAY_BUILD)/docker
DOCKER_DEB_MEMBERS := usr/bin/dockerd usr/bin/docker-proxy usr/libexec/docker/docker-init
DOCKER_BINARIES := $(addprefix $(DOCKER_DIR)/,$(DOCKER_DEB_MEMBERS))
FLANNEL_TARBALL := $(OVERLAY_BUILD)/flannel-cni.tgz
FLANNEL_BINARY := $(OVERLAY_BUILD)/flannel-cni/flannel

# The guest binaries the overlay ships, built from the sources under src/ that
# used to live in rancher-desktop-opensuse. Their names match the units under
# overlay/root and the paths the distro's Dockerfile installed them at.
GUEST_BIN := $(OVERLAY_BUILD)/guest
GUEST_BINARIES := $(addprefix $(GUEST_BIN)/, \
	$(if $(filter windows,$(TARGET_OS)), \
		rancher-desktop-guest-agent network-setup rd-image-copier rdd-guest vm-switch wsl-proxy, \
		rd-image-copier rd-init))
PORTS_SRC := $(shell find src/ports -name '*.go') src/ports/go.mod
WSL_GUESTAGENT_SRC := $(shell find src/wsl-guestagent -name '*.go') src/wsl-guestagent/go.mod src/wsl-guestagent/go.sum $(PORTS_SRC)
NETWORKING_SRC := $(shell find src/networking -name '*.go') src/networking/go.mod src/networking/go.sum $(PORTS_SRC)
RD_IMAGE_COPIER_SRC := $(shell find src/rd-image-copier -name '*.go') src/rd-image-copier/go.mod src/rd-image-copier/go.sum
RD_INIT_SRC := $(shell find src/rd-init -name '*.go') src/rd-init/go.mod src/rd-init/go.sum
RDD_GUEST_SRC := $(shell find src/rdd-guest -name '*.go') src/rdd-guest/go.mod src/rdd-guest/go.sum

OVERLAY_SOURCES := overlay/manifest.yaml overlay/nerdctl $(MKCERT) $(NERDCTL_BINARIES) $(DOCKER_BINARIES) $(FLANNEL_BINARY) \
	$(shell find overlay/root -type f 2>/dev/null) $(GUEST_BINARIES)
OVERLAY_TOOL_SOURCES := $(filter-out %_test.go, \
	$(wildcard cmd/distro-overlay/*.go pkg/overlay/*.go pkg/sparse/*.go))

# One timestamp for every entry the overlay writes, so the same commit always
# produces the same tarball. The raw image still differs on every build,
# because go-diskfs sets the ctime of each inode it creates to the current time
# and its Chtimes leaves ctime alone.
OVERLAY_MTIME := $(if $(SOURCE_DATE_EPOCH),$(SOURCE_DATE_EPOCH),\
	$(shell git$(EXE) log -1 --format=%ct 2>/dev/null || echo 0))

# Compressing the overlaid image dominates this build, and the image size
# matters only for a build we ship, so the default trades bytes for time. The
# packaging workflow overrides it.
XZ_OPTIONS ?= -1 --threads=0

# Kernel parameters to append to the guest image's boot entries, empty for
# everything we ship. A job sets it for a parameter that suits its own host,
# such as a clock setting for a CI runner, and resolves the value there rather
# than hardcoding one. No target depends on the value, so a build after a
# change reuses the image it already made; remove $(DISTRO_IMAGE) first.
KERNEL_PARAMS ?=

# STAGE_DISTRO names a locally built image to stage in place of the release the
# manifest pins, so a distro can be tested before it ships. Nothing checks its
# bytes against a checksum, so only a test build should set it.
STAGE_DISTRO ?=

# The guest agent's file name carries the target architecture, and
# pkg/guestagent embeds the one matching GOARCH, so a build for another
# architecture builds its own agent instead of reusing a stale one.
GUESTAGENT_BINARY := pkg/guestagent/lima-guestagent.$(TARGET_ARCH)
GUESTAGENT_GZ := $(GUESTAGENT_BINARY).gz

default: build-rdd
.PHONY: default

ldflags:
	@echo $(LDFLAGS)

build: build-rdd build-all-controllers
.PHONY: build

# Code signing for macOS - required for Virtualization.framework
# On macOS, sign binaries with virtualization entitlement using ad-hoc signature
# On other platforms, this is a no-op
ifeq ($(shell uname -s),Darwin)
define ATTACH_ENTITLEMENTS
codesign --force --verbose --entitlements macos-entitlements.plist --sign - $(1)
endef
else
define ATTACH_ENTITLEMENTS
@true
endef
endif

GOLANG_SOURCES := $(shell find . -name '*.go') go.mod go.sum
EMBEDDED_SOURCES := $(shell find ./cmd ./pkg -name '*.yaml' -o -name '*.json')

# Build the Lima guest agent from our Go dependency and compress it for embedding.
$(GUESTAGENT_BINARY): go.mod go.sum
	WSLENV=${WSLENV}:CGO_ENABLED:GOOS:GOARCH \
	CGO_ENABLED=0 GOOS=linux GOARCH=$(TARGET_ARCH) \
	go$(EXE) build -ldflags="-s -w" -o $@ \
		$(VENDOR_PREFIX)github.com/lima-vm/lima/v2/cmd/lima-guestagent

$(GUESTAGENT_GZ): $(GUESTAGENT_BINARY)
	gzip --to-stdout $< > $@

.INTERMEDIATE: $(GUESTAGENT_BINARY)

# The downloader runs on every build, because the staged file names have no
# architecture in them and only a rerun notices a build for a different one. It
# leaves up-to-date files untouched, so make does not redo the overlay.
# Naming the host makes `go run` build the tool for this machine; an empty
# GOOS or GOARCH would fall back to a target saved with `go env -w`.
$(PRISTINE_DISTRO): FORCE
	WSLENV=${WSLENV}:GOOS:GOARCH GOOS=$(HOST_OS) GOARCH=$(HOST_ARCH) \
	go$(EXE) run ./cmd/download-guest-deps --os $(TARGET_OS) --arch $(TARGET_ARCH) \
		--dest $(OVERLAY_BUILD) $(if $(STAGE_DISTRO),--stage 'distro=$(STAGE_DISTRO)')

# That same run stages these, so they have no recipe of their own.
$(MKCERT) $(NERDCTL_TARBALL) $(DOCKER_DEB) $(FLANNEL_TARBALL): $(PRISTINE_DISTRO) ;

# The overlay takes the container runtime from nerdctl-full, so containerd,
# runc and the CNI plugins follow the nerdctl version we pin. tar restores the
# archive's own timestamps, which predate the download, so without the touch
# make unpacks the tarball again on every build.
$(NERDCTL_DIR)/bin/nerdctl: $(NERDCTL_TARBALL)
	mkdir -p $(NERDCTL_DIR)
	tar --extract --gzip --file=$< --directory=$(NERDCTL_DIR) \
		$(addprefix bin/,$(NERDCTL_BIN_NAMES)) \
		$(addprefix libexec/cni/,$(CNI_PLUGIN_NAMES))
	touch $(NERDCTL_BINARIES)

$(filter-out $(NERDCTL_DIR)/bin/nerdctl,$(NERDCTL_BINARIES)): $(NERDCTL_DIR)/bin/nerdctl ;

# dockerd and its two helpers come out of Docker's docker-ce deb. extract-deb
# reads the ar and xz formats itself, since Windows has no ar to rely on. Like
# the downloader, it runs on the host, and it writes fresh files, so make sees
# them as newer than the deb.
$(DOCKER_DIR)/usr/bin/dockerd: $(DOCKER_DEB)
	WSLENV=${WSLENV}:GOOS:GOARCH GOOS=$(HOST_OS) GOARCH=$(HOST_ARCH) \
	go$(EXE) run ./cmd/extract-deb --dest $(DOCKER_DIR) $< $(DOCKER_DEB_MEMBERS)

$(filter-out $(DOCKER_DIR)/usr/bin/dockerd,$(DOCKER_BINARIES)): $(DOCKER_DIR)/usr/bin/dockerd ;

# The flannel tarball holds one file, named for the architecture. Renaming it
# on extraction keeps the manifest free of the architecture.
$(FLANNEL_BINARY): $(FLANNEL_TARBALL)
	mkdir -p $(dir $@)
	tar --extract --gzip --file=$< --directory=$(dir $@) flannel-$(TARGET_ARCH)
	mv $(dir $@)flannel-$(TARGET_ARCH) $@
	touch $@

# The guest binaries run inside the distro, so they cross-compile for its
# architecture. CGO is off, so the static build needs no cross toolchain. go -C
# builds each module in place; -o takes an absolute path because -C has changed
# the working directory.
define build-guest
	WSLENV=$${WSLENV}:CGO_ENABLED:GOOS:GOARCH \
	CGO_ENABLED=0 GOOS=linux GOARCH=$(TARGET_ARCH) \
	go$(EXE) -C $(1) build -ldflags="-s -w" -o $(abspath $@) $(2)
endef

$(GUEST_BIN):
	mkdir -p $@

$(GUEST_BIN)/rancher-desktop-guest-agent: $(WSL_GUESTAGENT_SRC) | $(GUEST_BIN)
	$(call build-guest,src/wsl-guestagent,.)

$(GUEST_BIN)/network-setup: $(NETWORKING_SRC) | $(GUEST_BIN)
	$(call build-guest,src/networking,./cmd/network)

$(GUEST_BIN)/vm-switch: $(NETWORKING_SRC) | $(GUEST_BIN)
	$(call build-guest,src/networking,./cmd/vm)

$(GUEST_BIN)/wsl-proxy: $(NETWORKING_SRC) | $(GUEST_BIN)
	$(call build-guest,src/networking,./cmd/proxy)

$(GUEST_BIN)/rd-image-copier: $(RD_IMAGE_COPIER_SRC) | $(GUEST_BIN)
	$(call build-guest,src/rd-image-copier,.)

$(GUEST_BIN)/rd-init: $(RD_INIT_SRC) | $(GUEST_BIN)
	$(call build-guest,src/rd-init,.)

$(GUEST_BIN)/rdd-guest: $(RDD_GUEST_SRC) | $(GUEST_BIN)
	$(call build-guest,src/rdd-guest,.)

guest-binaries: $(GUEST_BINARIES)
.PHONY: guest-binaries

# distro-overlay works on the uncompressed distro, so the build unpacks the
# pristine artifact and overlays that copy in place. The copy is over a
# gigabyte, and make deletes an intermediate after a failed or interrupted
# build as well as a finished one.
$(WORKING_DISTRO): $(PRISTINE_DISTRO) $(OVERLAY_SOURCES) $(OVERLAY_TOOL_SOURCES)
	@command -v xz >/dev/null || { \
		echo 'xz is missing; install it to build the guest distro image.' >&2; \
		exit 1; }
	xz --decompress --stdout $(PRISTINE_DISTRO) > $@
	WSLENV=${WSLENV}:GOOS:GOARCH GOOS=$(HOST_OS) GOARCH=$(HOST_ARCH) \
	go$(EXE) run ./cmd/distro-overlay --manifest overlay/manifest.yaml --source overlay \
		--profile $(DISTRO_PROFILE) --mtime $(OVERLAY_MTIME) \
		$(if $(KERNEL_PARAMS),--kernel-params '$(KERNEL_PARAMS)') --in-place $@

.INTERMEDIATE: $(WORKING_DISTRO)

$(DISTRO_IMAGE): $(WORKING_DISTRO)
	xz $(XZ_OPTIONS) --stdout $< > $@
	ls -lh $@

FORCE:
.PHONY: FORCE

# bin/rdd embeds the dashboard only when it has been staged, so building rdd
# doesn't need Node. `make --directory=dashboard` from the repo root stages it.
DASHBOARD_INDEX := $(wildcard pkg/steve/dashboard/index.html)
DASHBOARD_TAG := $(if $(DASHBOARD_INDEX),with_dashboard)

# The stamp changes only when DASHBOARD_TAG does, so bin/rdd rebuilds when the
# dashboard appears or disappears, even if the staged files are older than
# bin/rdd.
bin/.dashboard-tag: FORCE
	@mkdir -p $(@D)
	@test -f $@ && test "$$(cat $@)" = '$(DASHBOARD_TAG)' || echo '$(DASHBOARD_TAG)' > $@

# BUILD_RDD builds ./cmd/rdd with the distro into $(1), adding the tags in $(2).
define BUILD_RDD
WSLENV=${WSLENV}:CGO_CFLAGS:CGO_ENABLED:GOOS:GOARCH \
CGO_CFLAGS="$(SQLITE_CFLAGS)" CGO_ENABLED=1 \
GOOS=$(TARGET_OS) GOARCH=$(TARGET_ARCH) \
go$(EXE) build -tags="$(strip $(TAGS) with_distro $(2))" -gcflags="all=${GCFLAGS}" -ldflags="$(LDFLAGS)" -o $(1) ./cmd/rdd
$(call ATTACH_ENTITLEMENTS,$(1))
ls -lh $(1)
endef

# Only the rdd builds and bin/lima-controller embed the distro. Tests, lint and
# the other standalone controllers build without with_distro and do not need
# the image.
bin/rdd$(EXE): $(GOLANG_SOURCES) $(EMBEDDED_SOURCES) $(GUESTAGENT_GZ) $(DISTRO_IMAGE) $(DASHBOARD_INDEX) bin/.dashboard-tag
	$(call BUILD_RDD,$@,$(DASHBOARD_TAG))
build-rdd: bin/rdd$(EXE)
.PHONY: build-rdd

# Releases also publish rdd by itself. Only the app uses steve and the
# dashboard, so this build always leaves them out.
bin/standalone/rdd$(EXE): $(GOLANG_SOURCES) $(EMBEDDED_SOURCES) $(GUESTAGENT_GZ) $(DISTRO_IMAGE)
	@mkdir -p $(@D)
	$(call BUILD_RDD,$@,)
build-rdd-standalone: bin/standalone/rdd$(EXE)
.PHONY: build-rdd-standalone

# The rdd-forwarder is a small Win32 shim (vendored from ScoopInstaller/Shim,
# see src/rdd-forwarder) that the instance bin directory publishes per tool on
# Windows, where symlinks and hardlinks to bundled binaries are unavailable to a
# standard user. It is only built for Windows targets, natively on the Windows
# runners under MSYS2 bash. The defaults match the C toolchain build-rdd's cgo
# already uses there — mingw g++ for x86_64, clang++ for arm64 (the mingw gcc
# only targets x86_64). Override FORWARDER_CXX to cross-build elsewhere.
FORWARDER_SRC := src/rdd-forwarder/shim.cpp
ifeq ($(TARGET_ARCH),arm64)
FORWARDER_CXX ?= clang++
else
FORWARDER_CXX ?= g++
endif
FORWARDER_CXXFLAGS := -std=c++20 -O2 -municode -static -fno-exceptions -fno-rtti \
	-ffunction-sections -Wl,--gc-sections -s

bin/rdd-forwarder.exe: $(FORWARDER_SRC)
	$(FORWARDER_CXX) $(FORWARDER_CXXFLAGS) $< -lshell32 -o $@
	ls -lh $@
build-forwarder: bin/rdd-forwarder.exe
.PHONY: build-forwarder

# API Group Controller management - Auto-discovery of API groups
CONTROLLERS := $(patsubst cmd/%-controller,%,$(wildcard cmd/*-controller))

# Per-controller CGO settings (default is 0)
# lima-controller requires CGO on macOS for the vz driver (Virtualization.framework)
ifeq ($(shell uname -s),Darwin)
CGO_ENABLED_lima := 1
endif

# The lima controller embeds the guest agent, and the distro it extracts for
# the App's VM.
TAGS_lima := with_distro
bin/lima-controller$(EXE): $(DISTRO_IMAGE) $(GUESTAGENT_GZ)

# Generate build targets for API group controllers
define CONTROLLER_TARGETS
bin/$(1)-controller$$(EXE): $$(GOLANG_SOURCES) $$(EMBEDDED_SOURCES)
	WSLENV=${WSLENV}:CGO_ENABLED:GOOS:GOARCH CGO_ENABLED=$$(or $$(CGO_ENABLED_$(1)),0) \
	GOOS=$(TARGET_OS) GOARCH=$(TARGET_ARCH) \
	go$$(EXE) build -tags="$$(strip $(TAGS) $$(TAGS_$(1)))" -gcflags="all=$${GCFLAGS}" -ldflags="$(LDFLAGS)" -o $$@ ./cmd/$(1)-controller
	$$(call ATTACH_ENTITLEMENTS,$$@)
	ls -lh $$@
build-$(1)-controller: bin/$(1)-controller$$(EXE)
.PHONY: build-$(1)-controller

test-$(1)-controllers:
	go$$(EXE) test -v ./pkg/controllers/$(1)/...
.PHONY: test-$(1)-controllers

run-$(1)-controller: bin/$(1)-controller$$(EXE)
	$$<
.PHONY: run-$(1)-controller
endef

# Generate targets for each API group
$(foreach controller,$(CONTROLLERS),$(eval $(call CONTROLLER_TARGETS,$(controller))))

# The mock controller depends on static test data.
bin/mock-controller$(EXE): $(wildcard pkg/controllers/mock/testdata/*.json)

# Meta targets
build-all-controllers: $(addprefix build-,$(addsuffix -controller,$(CONTROLLERS)))
.PHONY: build-all-controllers

test-all-controllers: $(addprefix test-,$(addsuffix -controllers,$(CONTROLLERS)))
.PHONY: test-all-controllers

run-all-controllers: $(addprefix run-,$(addsuffix -controller,$(CONTROLLERS)))
.PHONY: run-all-controllers

# Code generation targets
generate-deepcopy:
	scripts/generate-deepcopy.sh
.PHONY: generate-deepcopy

generate-crds:
	scripts/generate-crds.sh
.PHONY: generate-crds

# We do not run this as part of `make generate`, because off Linux it needs a
# container engine.
generate-nerdctl:
	scripts/generate-nerdctl.sh
.PHONY: generate-nerdctl

# We do not run this as part of `make generate` as this requires the service
# to be buildable and runnable.
generate-typescript: bin/rdd$(EXE)
	../scripts/generate-rdd-client.sh
.PHONY: generate-typescript

generate: generate-deepcopy generate-crds
.PHONY: generate

verify-generate: generate generate-nerdctl generate-typescript
	@if [ -n "$$(git diff --name-only)" ]; then \
		printf "ERROR: Generated files are out of date. Run '%s' and commit the result.\n" \
			"make generate generate-nerdctl generate-typescript" >&2; \
		git diff --stat; \
		exit 1; \
	fi
.PHONY: verify-generate

run: bin/rdd$(EXE)
	$< service start
.PHONY: run

test: $(GOLANG_SOURCES) $(GUESTAGENT_GZ)
	CGO_CFLAGS="$(SQLITE_CFLAGS)" \
	go$(EXE) test -tags="$(TAGS)" ./...
	go$(EXE) -C src/rd-image-copier test ./...
.PHONY: test

lint-bats:
	$(MAKE) -C bats lint
.PHONY: lint-bats

# golangci-lint compiles the packages it analyses, so it fills the build cache
# that the other jobs restore.
lint-rdd: $(GUESTAGENT_GZ)
	CGO_CFLAGS="$(SQLITE_CFLAGS)" \
	go$(EXE) tool golangci-lint run --build-tags="$(TAGS)"
.PHONY: lint-rdd

lint: lint-bats lint-rdd
.PHONY: lint

format:
	go$(EXE) tool golangci-lint fmt
.PHONY: format

BATS_TARGETS := $(shell MAKEFLAGS= $(MAKE) -C bats --print-data-base --question --no-builtin-variables | awk -F: '$$1 ~ /^bats-/ { print $$1 }')
$(BATS_TARGETS): bin/rdd$(EXE)
	@$(MAKE) -C bats $@
.PHONY: $(BATS_TARGETS)

check: test lint verify-generate
.PHONY: check

clean:
	-rm -r bin
	-rm pkg/guestagent/lima-guestagent.*
	-rm pkg/embedded/distro.*.xz
	-rm -r $(OVERLAY_BUILD)
.PHONY: clean
