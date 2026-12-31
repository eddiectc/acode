# acode testing strategy

- **Date:** 2026-11-20
- **Status:** normative for the acode coding-agent application
- **Related:** [architecture](architecture.md),
  [coding standard](coding-standard.md), [limits](limits.md),
  [TUI](tui.md), [commands](commands.md), and the
  [aharness SDK testing strategy](https://github.com/eddiectc/aharness/blob/main/docs/testing-strategy.md)
- **Agent entry point:** [AGENTS.md](../AGENTS.md)

acode tests its application surfaces against the real aharness SDK. The SDK's
own unit, fuzz, and integration tests live in the aharness repository. Every
automated layer here is deterministic: no real network, no `time.Sleep`-based
waiting, no shared state outside `t.TempDir`, and fake provider/catalog/search
servers. A test that needs an operator-provided service skips unless an
environment variable names it.

## 1. Config and unit tests

`cmd/acode` unit tests cover the layers that are pure application logic:

- flag, environment, and JSON config-file precedence for every key;
- duration/integer/boolean parsing, negative and zero semantics, and unknown
  keys;
- provider/model/catalog resolution, including the local models.dev fixture,
  base-URL policy, and inherited values on resume/fork;
- mode selection and the task matrix for TUI, `-ui-json`, batch new/resume/fork,
  and terminal actions;
- `/settings` reading, validation, atomic write, preservation of unrelated
  keys, file modes, and workspace-path refusal;
- agent overrides, model/effort selection, and session-selection helpers;
- the embedded agent definitions: roster, exact descriptions and their byte
  counts, prompt bodies, tool grants, and operator-file precedence;
- the workspace-instructions reader: absent, empty, normal, at-cap, over-cap,
  invalid UTF-8, symlink, directory, unreadable, and nested-only;
- the engine exit-code mapping for missing, locked, invalid, unsupported, and
  configuration-class session opens;
- `internal/render` against a fake CDP WebSocket server: the handshake, frame
  fragmentation and control frames, fixed-script evaluation, the action set,
  click navigation and `final_url`, popup reporting, origin denial, session
  re-attachment, timeouts, screenshot normalization, and recorded-schema
  verification at the binary layer below;
- the usage-line drift test: every `model.Usage` field is set to a unique value
  and must appear in the marshaled `-ui-json` line, so a new SDK field fails
  until the protocol is updated;
- build metadata and version output.

`internal/tui` unit tests cover display-only behavior:

- composer editing, history, submit vs steering, interrupts, and quit;
- slash-command parsing, aliases, arguments, completion, help, and per-command
  idle/active behavior;
- transcript rendering, folding, raw/rich markdown, tables, thinking, notices,
  tool blocks, todo widget, and status/details;
- model, effort, session, file, table, image, settings, agents, child-view, and
  prompt/request overlays;
- prompt and exchange host views for recorded, reconstructed, capped,
  unrenderable, missing, and corrupt prompts, and for logging-off, in-flight,
  and cross-run exchanges, including a locked store appending while `Exchange`
  reads under `-race`;
- terminal sanitization and image path policy;
- run display lifetime: buffered events after the runner returns are drained in
  order without closing the channel, a stale SDK run ID cannot change the
  header, and a retry (`ModelStarted.Attempt`) is distinguishable from a new
  turn for the thinking block;
- live child view: a child delta renders before a progress event, a snapshot
  refresh replaces the live item without duplication, a queued delta for a
  snapshotted turn is ignored, tool starts pair with completions, a steer
  acknowledgement drops the queued line, a live finish makes the view
  read-only, concurrent sibling streams leave the focused view alone, and a
  sink invoked after the run stops returns nil;
- headless `x/vt` cell/style/cursor projection, SVG snapshots, and the
  `-ui-json` command/event/frame encoders;
- every `-ui-json` output line kind, and the usage object embedded in
  `run_finished`, against a stored line in `internal/tui/testdata/protocol`,
  compared as decoded values: renaming or dropping a member the stored line
  carries fails the test. The stored lines record the wire format beside
  [tui.md § -ui-json protocol v1](tui.md#-ui-json-protocol-v1).

Use the fake host and Bubble Tea fake input/output for app tests. Do not assert
on real terminal cells; assert on the headless screen or decoded protocol.

## 2. Integration tests

Integration tests build the `acode` binary once per package run and execute it
against a temporary workspace and state directory. The standard harness:

- sets `ACODE_MODELS_DEV_URL` to an `httptest` models.dev fixture;
- sets `-provider-base-url` or `ACODE_PROVIDER_BASE_URL` to an `httptest`
  provider prefix that serves Chat Completions, Responses, Messages, or Gemini
  generateContent under the catalog paths;
- sets `ACODE_STATE_DIR`/`-state-dir` to a temporary directory;
- runs with a fake `HOME` where needed, and asserts stdout, stderr, exit code,
  session log contents, and the absence of leaked child processes.

Cover at least:

- batch new/resume/fork, streaming and buffered, tool rounds, usage/cost, and
  terminal statuses;
- all supported dialects and the catalog model picker/refresh actions;
- authenticated LiteLLM `/model/info` discovery, model selection, and native
  routing without models.dev or a seed file;
- resume/fork after interruption, unpaired calls, and torn final lines;
- recorded custom tools: `web_render` is offered and recorded on a new session,
  answers `unavailable` with no endpoint, resumes unchanged, refuses a resume
  after the recorded schema changes, and leaves a pre-render session's contract
  untouched; plus authorization, todo restoration, and delegation with child
  logs and folded accounting, including a focused child view that shows streamed
  child text before `SubagentFinished` and a batch resume that cannot start a
  child at all;
- the recorded session contract: prompt version, `appended_prompt` on new TUI
  and batch sessions, retention on resume, inheritance on fork, the acode
  identity line inside `system_prompt`, the seed appearing once after a blank
  line, a child recording it once without its own `appended_prompt`, a batch
  prompt carrying no agent catalog, and the grant split (`tools` unset,
  `root_tools` without `delegate` for a batch-created session, and a TUI resume
  of that session that cannot dispatch `delegate`);
- web search against a fake SearXNG and web fetch against fake builtin/Crawl4AI
  endpoints, including unconfigured and failure results;
- image generation against a fake OpenAI-compatible images endpoint: the tool is
  offered and answers `unavailable` with no provider, a configured call saves
  the workspace image that `read_image` opens in the same session, an incomplete
  provider is a startup config error (exit 2), and the key never reaches the
  startup log, session log, `/request`, or settings view;
- model generation against a fake OpenAI-compatible 3D provider endpoint: the
  tool is offered and answers `unavailable` with no provider, a configured call
  saves a validated `.glb` in the workspace, an incomplete provider is a startup
  config error (exit 2), an invalid GLB is `invalid_model`, and the key never
  reaches the startup log, session log, `/request`, or settings view;
- a workspace image read through `read_image`, asserting the declaration
  reaches the model, the image part appears in the next provider request, and
  the recorded `tool_result` carries the media type, plus the `unavailable`
  result for a model the catalog marks text-only and for a mid-session switch
  to one, and the `invalid_image` result (run completes, no image recorded
  or delivered) for a header-valid PNG a full decoder rejects;
- TUI and `-ui-json` end to end: startup/seed, streaming before completion,
  slash commands including `/prompt` and `/request` with and without
  `log_requests`, settings, model/effort selection, resume/fork, steering,
  interrupt/cancel, delegation roster and child focus, and frame/snapshot caps;
- terminal safety: resize mid-stream, OSC 52/ESC/CSI injection in model and tool
  text, and clean restore on quit and signal.

The TUI tests use the fake host and `-ui-json` for deterministic automation; a
real PTY is reserved for the manual smoke.

## 3. Fuzzing

Fuzz the app trust boundaries:

- `FuzzSanitize` for terminal-safe text;
- `FuzzRenderMarkdown` for markdown/render limits;
- `FuzzDecodeCommand` for the `-ui-json` command decoder;
- `FuzzParseArgs` for the `web_render` argument decoder.

Fuzz targets must not panic, must keep output valid UTF-8, and must respect the
documented caps. Each target carries a seed corpus in
`internal/tui/testdata/fuzz`, so `go test` runs those stored inputs as well as
the inline `f.Add` seeds. Session, provider-stream, catalog, history, and tool
fuzz targets live in aharness.

## 4. Manual smoke

Run the manual matrix only when a change touches the actual terminal surface,
signals, images, or the real provider. Record the exact environment and any
pending checks.

- Real provider: new session, streamed tool round, steer, `Esc`/first
  `Ctrl-C`, second `Ctrl-C`, resume, fork, and a second message.
- Terminal: at least one local emulator and tmux at 80x24 and 200x60; mouse
  capture and `Shift` selection; resize during a stream; `F3` folding; `F4`
  editor; `/settings`, `/resume`, `/model`, `/effort`, `/agent-hub`, and
  `/agents`.
- `-ui-json`: drive `run`, `wait`, `resize`, and `snapshot` at both sizes; check
  frames, SVG, style truncation, and error codes.
- Images: Kitty and glyph fallbacks, oversized files, and a resumed transcript.
- Web rendering: set `ACODE_RENDER_SMOKE_URL` to a real CDP sidecar and run the
  gated `TestRealSidecar*` and `TestBinaryWebRenderRealSidecar*` tests against a
  local dev server; then repeat by hand with the user's dashboard.
- Calibration: set `ACODE_RENDER_CALIBRATION_A` and `_B` to two CDP endpoints
  and run `TestCalibration`. It compares rects, a default style set, and the AX
  tree on a fixture page within a one-pixel and four-channel tolerance. Running
  it with both endpoints on one engine exercises the comparison and proves
  nothing about fidelity; the reference-engine run is the outstanding gate.
- Sandbox: `scripts/acode-bwrap` with the binds and `--shell` in
  [isolation.md](isolation.md).
- Container: run `make dist` and then `make image`, then run the documented
  Podman and Docker invocations in [container.md](container.md), including
  `scripts/acode-docker` and `scripts/acode-podman` from two project
  directories at once with distinct container names. Check that the
  TUI starts with `-it`, that a state volume survives `--rm`, that the UID/GID
  mapping can write the workspace and the state directory, that `run_command`
  works (`/bin/sh` and git are present), and that `acode -version` reports a
  version and a VCS revision: the tag on a published image, the module version
  and the local revision on a `make dist` build.

A smoke that was not run is pending, not verified. Do not describe it
otherwise.

## 5. Writing tests

[Coding standard §7](coding-standard.md#7-testing) owns Go practice. These are
the concrete patterns that keep this suite deterministic, hermetic, fast, and
non-vacuous:

- **Wait on events, never elapsed time.** Do not sleep or poll to wait. Signal
  completion with a channel, a notifying writer, or a wake channel. Use
  `testing/synctest` for fake clocks and deadlines, and a FIFO or pipe read
  with a deadline for cross-process sync. A `time.After` select is a failure
  guard, not a way to wait for a pass.
- **Inject timers instead of waiting them out.** A production interval that a
  test must exercise (poll tick, grace period, settle) is a field with the
  production default, overridden small in the test. Timeout tests use the
  shortest timeout that still reaches the path under test.
- **Bound every wait and clean up every resource.** A wait without a failure
  timeout can hang the suite. Kill and reap a manually started process from
  `t.Cleanup`, including failure paths. Register a release closure for any
  handler blocked on a test channel so server shutdown cannot hang after an
  assertion. Check exit codes; never treat any `*exec.ExitError` as success.
- **Fail on the test goroutine.** `t.Fatal`/`t.Fatalf` runs only on the test
  goroutine (or the root of a `synctest` bubble). HTTP handlers and worker
  goroutines report with `t.Errorf` or send the error on a channel. Helpers
  that need a `*testing.T` call `t.Helper` and fail through it rather than
  panicking.
- **Keep fixtures hermetic.** Every hand-built `config` that can reach catalog
  code names the fake models.dev URL. Do not depend on ambient environment,
  the operator's `HOME`, or a public endpoint. Fake servers close from
  `t.Cleanup`.
- **Wait for rendered writes in display tests.** `-ui-json` frame sync waits
  for a renderer flush, not a sleep; raw Bubble Tea tests wait for a rendered
  output write or a state reply. A test must not reintroduce a timing guess
  into the display path.
- **Parallelize what is pure.** Pure tests and subtests call `t.Parallel()`.
  Keep `t.Setenv`/`t.Chdir`, package-global mutation, and shared fixtures
  sequential; split the test rather than reaching for a lock. Run
  `go test -race -count=10` on a touched package that gained parallelism.
- **Use the real binary only where the boundary matters.** Build it once with
  the shared harness. Exit codes, signals, file modes, TTY handling, and the
  `-ui-json` process protocol need the binary; seed runs and startup rejection
  paths use the in-process harness. One invocation per distinct behavior.
- **Assert semantics, not serialization.** Decode JSON and compare values or
  full structs; use `errors.Is`/`errors.As` where a sentinel exists. Message
  text is asserted only for documented properties such as naming the path or
  key, or proving a secret is absent. Remove vacuously true checks and dead
  `_ =` statements.
- **Do not test wiring twice.** No tests for trivial getters, forwarding, or
  incidental defaults unless they pin a documented contract. Before adding a
  test, find existing coverage and extend a table or subtest instead of
  duplicating the scenario. A test name states the behavior it protects.
