# Agent instructions

This repository is **acode**, the first-party coding-agent application. It
depends on the [aharness SDK](https://github.com/eddiectc/aharness) for the
model/tool loop, model adapters, built-in tools, session store, and durable
contracts. acode owns the CLI, TUI, configuration, signals, presentation, and
exit codes. Do not copy SDK logic into this repository; change the aharness
module and update the dependency.

The Go coding standard is [docs/coding-standard.md](docs/coding-standard.md).
Read it before editing Go code. It is normative: **MUST** / **SHOULD** / **MAY**
are defined there, and it wins over other docs on Go practice. App structure,
host composition, modes, and exit codes are in
[docs/architecture.md](docs/architecture.md); the flag/env/config layers are in
[docs/configuration.md](docs/configuration.md); the TUI and protocol are in
[docs/tui.md](docs/tui.md) and [docs/commands.md](docs/commands.md); caps live
in [docs/limits.md](docs/limits.md); the host tool is in
[docs/web-render.md](docs/web-render.md); the testing strategy is in
[docs/testing-strategy.md](docs/testing-strategy.md); the execution boundary and
the container image are in [docs/isolation.md](docs/isolation.md) and
[docs/container.md](docs/container.md); the branch, commit, and release process
are in [docs/release.md](docs/release.md); and how a change is reviewed is in
[docs/review.md](docs/review.md).
Every change verifies
against [docs/definition-of-done.md](docs/definition-of-done.md). The
[documentation map](docs/README.md) explains where reference and research live;
prospective work is an issue, never a file in this tree.

Non-negotiables:

- Runtime dependencies stay at zero by default beyond the SDK and the approved
  TUI stack. Use the standard library; exceptions MUST satisfy the
  justification requirements in the coding standard §3. Do not add a second
  application framework, a theme system, another markdown/chart library, a CLI
  framework, or a UUID/JSON Schema/retry library.
- `cmd/acode` is wiring and I/O only. `internal/tui` is display-only. Do not
  implement a loop, projection, built-in tool, provider adapter, or session
  schema here. A host-owned tool registered through `engine.Spec.CustomTools`
  is the one exception: it belongs here only when it needs an
  operator-provisioned endpoint plus a per-call host policy over origins the
  operator names, with no approval surface in either front end, and its schema
  is a recorded session contract ([web-render.md](docs/web-render.md)).
- Never work around aharness. The SDK is owned by the same author and open to
  suggestions, so a missing capability, wrong contract, or awkward API is fixed
  there, not here. Propose the change upstream; do not add app-side shims,
  patches, vendored copies, `replace` forks, or duplicated contract logic to
  compensate for the SDK.
- Pin the aharness dependency to a tagged release in `go.mod`.
- The published image carries no project toolchain: it is a run artifact, and a
  compiler in it would be dead weight for most workspaces. The stack image
  (`compose/Dockerfile`) is the build environment and does carry Go, Rust,
  Godot rendering headlessly on Wayland via cage/Mesa, and gh. A workspace
  that needs another language copies that file and selects its own in
  `compose.local.yaml`
  ([container.md §6](docs/container.md#6-building-the-image)). Never add a
  toolchain to the published `Dockerfile`, and never work around a missing
  compiler by adding one to an image that only runs.
- Route workspace paths through the SDK's `tools.Workspace`/`os.Root` policy.
- Kill the whole process group on command timeout or cancellation through the
  SDK; never leave child processes behind in the app.
- Use `encoding/json/v2` + `jsontext` for JSONL and protocol JSON; sanitize
  invalid UTF-8 before it reaches the transcript or log.
- A change is reviewed in a context that did not write it. Do not treat a green
  `make dod`, or your own re-reading of a diff you produced, as a review
  ([review.md](docs/review.md)).
- TUI tests use the fake host and Bubble Tea fake input/output; integration
  tests use fake provider/catalog/search servers and `t.TempDir`. No real
  network or `time.Sleep`-based waiting. A test that needs an operator-provided
  service MUST skip unless an environment variable names it.

Prose follows [docs/writing-standard.md](docs/writing-standard.md). Where prose
disagrees with the code or its tests, the code wins, and the doc is fixed or
deleted in the same change.

When in doubt, prefer the smaller stdlib solution. If other docs conflict, the
coding standard wins on Go practice; note the conflict in the change.
