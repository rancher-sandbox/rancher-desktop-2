# Review policy

This file tells reviewers, people and AI assistants alike, what to flag in a change to this repository, at what severity, and what to leave alone. It assumes the conventions in `AGENTS.md`, and a change that breaks one of them is a finding.

## Project stage

- An upgrade from Alpha 3 to Beta 1 doesn't keep the user's data, so while the version in `package.json` is an alpha, don't ask for migrations or for compatibility with data that an earlier build wrote.
- Once Beta 1 has shipped, flag a change that loses the user's images, containers or Kubernetes workloads across an upgrade from Beta 1 or later.
- The UI comes back feature by feature, and each disabled feature has an open "Restore feature:" issue. Code behind a commented-out nav entry or tab is latent, and some inherited code is unreachable even on a page that opens. Report a finding in such code as latent. Before reporting one as live, trace its entry point through the nav entry or link, the main-process handlers for the page's requests, and the mount site.
- Don't ask to fix or delete placeholder code, such as commented-out markup, imports and props kept for a feature that comes back, in a PR that doesn't restore that feature.
- The renderer is moving onto RDD's `App` resource in stages, so a store or service may switch over before the UI that uses it. Before calling an unfinished migration an oversight, check whether it is intended and tracked.
- Until that move finishes, some components still use the legacy `settings` IPC while others write the App spec through `preferences/modify`. Check a change to a shared component under `components/form/` against callers of both kinds.
- Renderer error handling is tracked in #574 ("RDA: Error handling"). While it is open, don't ask for a `.catch` or console logging on a fire-and-forget store dispatch; that work belongs to #574.
- Many files in `pkg/rdd-client/` are copies of `@kubernetes/client-node` (see its README), and they stay close to upstream. Note any change to one, and prefer a fix outside the copied file.
- The app's updater isn't wired up yet. Rate updater findings, such as asset selection or installed clients missing a renamed release asset, as latent until the app has an update channel.
