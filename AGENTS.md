# Conventions for this repository

This repository holds the Rancher Desktop control plane, RDD (the `rdd` binary), under `rdd/`. Everything else, `package.json` included, belongs to the Electron app, and most of the app's code is under `pkg/rancher-desktop/`. `CONTRIBUTING.md` covers pull requests and commit sign-off, and `rdd/docs/development.md` covers building and debugging rdd. The API and design docs in `rdd/docs/design/` are the contract, so change them together with the code; `rdd/docs/design/style-guide.md` sets the terms they use. Before reviewing a change, read `REVIEW.md`.

## Languages and platforms

- Write new code in Go, bash or make. The Electron app may also use TypeScript, but write a new helper program in Go even there. A build script under `scripts/` may use TypeScript too. Use PowerShell only where Windows needs it, and don't add another language, such as Python, Perl or Rust.
- `.github/workflows/smoke-test.yaml` lists the Linux distributions we support. We don't support older releases such as RHEL 8 or SLES 15, so don't add code for them.

## Build and test

- Before pushing, run `yarn test:unit:jest` and `yarn lint:typescript:fix` for app changes, and `make -C rdd check` (tests, lint and generated files) for RDD changes. Without a working host Docker, the generated-files step boots a VM of its own to run the client generator.
- Put regenerated files (deepcopy code, CRDs, the nerdctl stub and the TypeScript client) in a commit of their own, apart from the change that made them stale. A regeneration can add thousands of lines, and reviewers skip such a commit (see `REVIEW.md`).
- Run a BATS file with `RDD_INSTANCE=bats make -C rdd/bats bats-file FILE=tests/<dir>/<file>.bats`, never with `bats` or `npx`, because the Makefile target first rebuilds rdd and the controllers.
- Always set `RDD_INSTANCE` for BATS. Without it, the timeout wrapper's cleanup after each run targets rdd's default instance and can SIGKILL your own VM.
- In a fresh checkout, `go build ./...` and `go test ./...` in `rdd/` fail because `rdd/pkg/guestagent` embeds a gitignored `lima-guestagent.<arch>.gz`. Build it in `rdd/` with `make pkg/guestagent/lima-guestagent.<arch>.gz`; `make`, `make test` and `make lint-rdd` build it too.
- CI runs the Go tests without `-race`, so run `GOFLAGS=-race make -C rdd test` when you change Go code. The target sets the build tags and cgo flags that a bare `go test` misses.
- CI doesn't type-check renderer code, `.vue` files or the build scripts under `scripts/`, and the ESLint transition block in `eslint.config.mts` turns off `no-unused-vars`. So type errors, wrong-arity calls and unused imports all pass CI. `yarn install` installs `tsc` from the `typescript` package; never add the npm package named `tsc`, which is an old, deprecated release of the compiler. Run `node_modules/.bin/tsc --noEmit --project tsconfig.json` on your branch and on the merge-base and compare the two error lists. Given file names instead, `tsc` stops with error TS5112, and with `--ignoreConfig` added it loses the path mappings in `tsconfig.json`. `tsc` doesn't check the types in `.vue` files, so when you change a signature, grep every caller.
- CI's `Lint TypeScript` job runs ESLint with `--max-warnings=0`, so a rule set to `warn` fails the job just like an error.

## RDD and its controllers

- RDD's embedded kube-apiserver doesn't run a garbage collector, so deleting an owner leaves its children in place. Delete every resource explicitly from a reconciler or finalizer; `base.DeleteOwnedResources` finds the children by owner reference.
- A controller cleans up only the resources it owns. A parent deletes its child and waits for it to disappear, and the child's finalizer cleans up everything downstream. Code that changes another controller's resources is a design violation; move that work into the owning controller or its finalizer. `rdd/docs/design/controllers.md` describes how ownership works.
- With server-side apply, when a field manager omits a field it set before, the apply deletes that field unless another manager also owns it. A generated apply-configuration setter drops an empty map or slice and a nil struct pointer from the request, so passing one of those also omits the field. On each branch that feeds an apply, check what the apply sends, not only what the branch computes. When you move a field between managers, the new owner must claim the field and the old owner must drop its claim on it. Once Beta 1 has shipped, check this against objects that an earlier release wrote.
- If the `Start` of a `manager.Runnable` added with `mgr.Add()` returns an error, controller-runtime stops every controller in the shared manager, and RDD keeps running without them. controller-runtime doesn't retry a Runnable, so a bootstrap Runnable must retry internally and return nil.
- For status conditions:
  - Make every early error return set the same failure or health flag as the success path, and trigger the same retry.
  - Gate health on the condition's `Status` (`== metav1.ConditionTrue`). Read `Reason` only where the API contract defines its values, and compare it through the exported constants in the API types package. A comparison against a string literal in another package breaks when one side renames the reason, and neither package's tests fail.
  - Match a readiness loop's all-versus-any check to the documented invariant.
  - Stamp `observedGeneration` from the same read the condition came from, not from a later `Get`.
- When `Reconcile` returns `ctrl.Result{}, nil`, make sure a watch event will call it again. If the reconciler creates a resource that it doesn't `Owns()` or `Watches()`, or logs and swallows an error, return a `RequeueAfter`. Otherwise the work stalls until an unrelated event or controller-runtime's 10-hour resync, because rdd doesn't set a `SyncPeriod`.
- controller-runtime ignores `RequeueAfter` when `Reconcile` also returns an error. So when one pass reconciles several independent objects, record each object's failure on that object, and return the shortest `RequeueAfter` without an error. Return an error only when the whole pass fails.
- Take the context from the caller, so that shutdown reaches the work. Use `context.Background()` only in setup code that runs before the manager starts and in cleanup that must outlive a cancelled parent, each with a comment saying why.
- `api.MirrorName` gives mirror objects deterministic names, so an object is often deleted and recreated under the same name, and a reconciler can fetch the replacement before it handles the deletion. If a reconciler tracks in-memory work per object, key that work by UID, and release the old UID's work when a `Get` returns a different UID. The compose controller's `composeRequest`, for example, stores the UID in a typed request. Don't release the work only on NotFound, because while the replacement exists, `Get` never returns NotFound.
- When the App stops or the selected engine changes, the engine controller deletes every `Container`, `Image`, `Volume` and `ContainerNamespace` mirror, and they come back only at the watcher's next full sync. `ComposeProject` objects stay. So a webhook or controller that requires a mirror to exist fails through every VM boot and after every stop, and the client sees that failure. Check state built from mirror delete events against the mirror objects that exist, above all when a finalizer waits on that state.
- Don't repeat a CRD `enum`, `pattern`, `maxLength` or `required` constraint in a validating webhook. Schema validation runs first, so the webhook rule never fires. Mutating webhooks run before schema validation, so write a defaulter to cope with values that the schema would reject.
- The `replace` block in `rdd/go.mod` pins every Kubernetes staging module (`k8s.io/api`, `k8s.io/client-go` and the rest) to the release that matches `k8s.io/kubernetes`, and `rdd/scripts/go-module-k8s-bump` maintains those lines. A `require` line can therefore name a newer version than the build compiles, so read the effective version with `go list -m <module>` in `rdd/` before relying on a library's behavior. For Lima, which may point at a fork, see `rdd/docs/development.md`.
- The CLI (every command except `rdd svc serve`) logs through logrus to the terminal. `rdd svc serve` and the controllers it runs log through klog, directly or through controller-runtime's logr, to `rdd.stderr.log`. Match the logger to the process that runs the code.
- Outside developer mode the CLI shows `warn` and above (`rdd/docs/design/environment.md`), so every `logrus.Warn` reaches the user's terminal; keep routine fall-through paths below `warn`. BATS runs `rdd` from the source tree in developer mode, where the default is `debug`, so tests see messages that users don't.
- When a controller spawns a subprocess, check verbosity with `logger.V(1).Enabled()`, not `logrus.GetLevel()`.
- Every package in the `rdd` module runs on the host, so its `*_linux.go` files run on the user's Linux desktop kernel, not in the guest VM or WSL. The Go modules under `rdd/src/`, each with its own `go.mod`, build for the Linux guest, as does the Lima guest agent that rdd embeds. CI's `ubuntu-latest` kernel is new, so a passing Linux job doesn't show that the code works on older kernels.
- RDD runs on the host but describes a Linux guest, so a library default taken from the host platform describes the wrong machine. The host's `syscall` constants number signals above SIGTERM differently on macOS, so the containerd backend keeps its own Linux signal table. A containerd matcher built from `platforms.Default()` matches the host, not the guest.
- When more than one component builds a path, give it a single owner. In Go that is an `instance` accessor, and for bats (as an `RDD_<KEY>` variable) and the app (`RDDPaths` in `pkg/rancher-desktop/utils/paths.ts`) it is an `rdd svc paths` key. Don't build a second copy by hand, even one that is correct today. A path that only one component builds and uses doesn't need an owner.
- In the `rdd` module, `rdd/.golangci.yml` forbids `t.Fatal*`, so use `gotest.tools/v3/assert` in tests. For a timeout or an unreachable branch, use `assert.Assert(t, false, msg)`.

## Electron app

- `mockModules` (`pkg/rancher-desktop/utils/testUtils/mockModules.ts`) wraps `jest.unstable_mockModule`, which affects only modules imported after it runs. Call it first, then load the code under test with a top-level `await import(...)`. A static `import` leaves the mock unused, and the spec still passes. To keep the built-in stub for `electron`, `@pkg/entry/store` or `@pkg/utils/logging`, pass `undefined` for it, not `{}`.
- `pkg/rdd-client/gen/` is generated by `make -C rdd generate-typescript`, and CI's `Verify generated files` job fails on drift. CRD descriptions end up in the generated models, so a change to a CRD, doc comments included, needs a regenerated client. Don't edit generated models by hand.
- In a PR that changes both the rdd API and the app, put the rdd changes first, then the regenerated client, then the app changes that use the new bindings.
- Every e2e spec that calls `startRancherDesktop` must call `teardown(electronApp, testInfo)`, from `test.afterAll` when its tests share one app. Only `teardown` saves the trace and deletes the spec's rdd instance. Without it, the spec leaks a control plane and loses its diagnostics while every test still passes.
- Components answer questions about store state through getters used in `computed()`. In new component code, use such a getter, or add one, instead of working the answer out from `store.state`. This matters most where a getter already computes part of the answer, such as `preferences/canApply`. Older components still read state directly; don't copy them.
- Write new Vue components with the Composition API, in `<script setup lang="ts">`. Most existing components use the Options API; don't copy them.

## Comments and docs

- Keep API and design docs to the contract, and leave implementation detail to the code. Leave out, for example, a doc table that maps each action to its internal call.
- In a new TODO, name the issue that tracks the work, and open an issue if none exists.
- Write comments, docs and examples for a human reader. Leave out trailing clauses of filler, and text addressed to an AI assistant, such as a README paragraph phrased like a prompt. Leave out review finding IDs too, and anything else that becomes meaningless once the review is over.

## Shell scripts and BATS

Older scripts and tests don't all follow these rules; hold new code to them.

### Shell scripts

- Shell under `rdd/bats/` must pass `make -C rdd/bats lint`. CI doesn't lint shell anywhere else, so on any other script you change, run `shellcheck` and `shfmt` yourself with the flags of the `lint-shell` target in the top-level `Makefile`.
- Hold shell in a workflow `run:` block to `shellcheck --enable=all`, except SC2154, but not to shfmt; keep the YAML file's indentation. CI doesn't lint it.
- In scripts, Makefiles, Dockerfiles and workflows, prefer long options where every target platform accepts them, such as `set -o errexit -o nounset -o pipefail` over `set -euo pipefail`. Shell runs on macOS, Linux and MSYS2, and BSD `rm` and `mkdir` reject long options, so keep `rm -f`, `rm -rf` and `mkdir -p` short, along with `-v` and `-h`. shellcheck doesn't catch GNU-only options.
- Declare one variable per `local` line. Write `local a=$1` and `local b` on separate lines instead of `local a=$1 b`. Neither shellcheck nor shfmt enforces this, and older code breaks it, so don't copy the old form. A `local x=(a b)` array is one variable.

### BATS tests

- Don't use `local` inside a `@test` block; each test already runs in its own subshell.
- Name a variable in uppercase when one function sets it and another reads it, even when only one file uses it. BATS built-in variables such as `output`, `status`, `lines`, `stderr` and `stderr_lines` are the exception.
- Use `run -0` only when a later check reads its result: `${output}`, `${status}`, or a bats-assert call such as `assert_line`. When a command's success is the whole assertion, call it directly; bats's `set -e` fails the test on a non-zero exit.
- Prefer `run -0 cmd; value=${output}` to `value=$(cmd)`. When the command fails, `run -0` reports the command, its status and its output, while a failed substitution doesn't show the command's stdout. `local value=$(cmd)` hides the failure altogether.
- Use `run_e` (`rdd/bats/helpers/utils.bash`) instead of `run --separate-stderr`.
- Make a failing check show the expected and actual values. Use bats-assert (`assert_output`, `assert_line`, `assert_equal`) instead of a bare `grep --quiet`, `test` or `[[ ... ]]`.
- `assert_output` with no argument checks only that `${output}` is non-empty, and `refute_output` that it is empty; use them instead of `[ -n "${output}" ]` or `[ -z "${output}" ]`. Pass a heredoc as `assert_output -`. Without the `-`, `assert_output` ignores the heredoc and checks only for non-empty output.
- In a test file that uses the container engine, pass `containerEngine.name="${RDD_CONTAINER_ENGINE}"` to the `rdd set` that creates the App. The App defaults to moby, so without it a run with `RDD_CONTAINER_ENGINE=containerd` still tests moby.
- In a branch that runs under one engine only, such as either arm of `if using_docker; then … else … fi`, call `docker` or `nerdctl` directly. Keep `ctrctl` for calls that serve both engines.
- Under MSYS2 on Windows:
  - Pass host paths to a native Windows executable, such as `docker` or `wsl.exe`, through a helper from `rdd/bats/helpers/paths.bash`: `host_path` (`C:/x`) for the docker CLI, `winpath` (`C:\x`) for other tools. `load.bash` exports `MSYS_NO_PATHCONV=1`, so MSYS2 doesn't convert them for you.
  - The `rdd()` wrapper (`rdd/bats/helpers/commands.bash`) runs `cygpath -w` on arguments that look like host paths, such as anything under `/tmp` or `/usr/bin`, even when the argument is meant for the guest. So pass a guest path to `rdd limavm shell` inside a `sh -c` script, not as an argument of its own.
  - Stop or check Windows processes with `process_kill` and `assert_process_alive` from `rdd/bats/helpers/os.bash`. MSYS2's `kill` can't reach Win32 processes.
  - Bats converts the `RDD_*` paths out of native Windows form, so they never equal what a native tool prints, such as a registry value or `powershell.exe` output. Convert with `winpath` before comparing, or fold case and slash direction on both sides. Otherwise a presence check fails, and an absence check passes without testing anything.
- On Windows and across platforms:
  - Set `WSL_UTF8=1` on `wsl.exe` calls so non-ASCII output decodes, and capture stdout and stderr together.
  - Don't base a cross-platform feature on symlinks, which Windows can't always honor.
  - Write BATS fixture files with `create_file` (`rdd/bats/helpers/utils.bash`). Under WSL it writes through PowerShell, so Windows isn't left with ghost files it can't delete.
  - Describe a feature that Windows lacks as a known gap in one place, instead of in caveats scattered across unrelated code.
