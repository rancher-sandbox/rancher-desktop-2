# Conventions for this repository

This repository holds the Rancher Desktop Electron app under `pkg/rancher-desktop/` and its control plane, RDD (the `rdd` binary), under `rdd/`. `CONTRIBUTING.md` covers pull requests and commit sign-off, and `rdd/docs/development.md` covers building and debugging rdd. The API and design docs in `rdd/docs/design/` are the contract, so change them together with the code; `rdd/docs/design/style-guide.md` sets the terms they use. Before reviewing a change, read `REVIEW.md`.

## Build and test

- Before pushing, run `yarn test:unit:jest` and `yarn lint:typescript:fix` for app changes, and `make -C rdd check` (tests, lint and generated files) for RDD changes. Without a working host Docker, the generated-files step boots a VM of its own to run the client generator.
- Run a BATS file with `RDD_INSTANCE=bats make -C rdd/bats bats-file FILE=tests/<dir>/<file>.bats`, never with `bats` or `npx`, because the Makefile target first rebuilds rdd and the controllers.
- Always set `RDD_INSTANCE` for BATS. Without it, the timeout wrapper's cleanup after each run targets rdd's default instance and can SIGKILL your own VM.
- In a fresh checkout, `go build ./...` and `go test ./...` in `rdd/` fail because `rdd/pkg/guestagent` embeds a gitignored `lima-guestagent.<arch>.gz`. Build it in `rdd/` with `make pkg/guestagent/lima-guestagent.<arch>.gz`; `make`, `make test` and `make lint-rdd` build it too.
- CI runs the Go tests without `-race`, so run `GOFLAGS=-race make -C rdd test` when you change Go code. The target sets the build tags and cgo flags that a bare `go test` misses.
- CI doesn't type-check renderer code, `.vue` files or the build scripts under `scripts/`, and the ESLint transition block in `eslint.config.mts` turns off `no-unused-vars`. So type errors, wrong-arity calls and unused imports all pass CI. Run `node_modules/.bin/tsc --noEmit --project tsconfig.json` on your branch and on the merge-base and compare the two error lists. Given file names instead, `tsc` stops with error TS5112, and with `--ignoreConfig` added it loses the path mappings in `tsconfig.json`. `tsc` doesn't check the types in `.vue` files, so when you change a signature, grep every caller.
- CI's `Lint TypeScript` job runs ESLint with `--max-warnings=0`, so a rule set to `warn` fails the job just like an error.
