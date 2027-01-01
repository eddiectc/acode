# acode configuration

- **Date:** 2026-11-13
- **Status:** current for acode.
- **Related:** [architecture](architecture.md), [limits](limits.md),
  [coding standard](coding-standard.md), [documentation map](README.md).

acode takes all runtime configuration from three layers plus built-in
defaults. There is no project-local config, no profile system, and no plugin
configuration.

## 1. Precedence

Highest first:

1. **Explicit flag**, for example `-model`.
2. **Environment variable**, for example `ACODE_MODEL`.
3. **Config file key**, for example `"model"` in `<state-dir>/config.json`.
4. **Built-in default**, for example "no model; required for a new session".

Resolution is per setting, not per layer: a config file can supply the model
while the environment supplies the workspace and a flag supplies the timeouts.
"Explicit" means supplied by any of layers 1–3. That matters where an explicit
value changes behavior beyond the value itself — a context window is clamped to
the model ceiling, and an output budget clears an inherited one — so a
file-supplied value behaves exactly like a flag-supplied one.

## 2. Config file

| Item | Value |
|---|---|
| Flag | `-config <path>` (an empty value disables the file) |
| Environment | `ACODE_CONFIG` |
| Default | `<state-dir>/config.json` |
| Format | one JSON object; unknown keys are rejected |
| Max size | 1 MiB |

An explicit `-config` or `ACODE_CONFIG` path must exist: a typo is a config
error (exit 2) rather than a silent fallback to defaults. The implicit
`<state-dir>/config.json` is optional; a missing one is not an error. The state
directory is resolved from `-state-dir`/`ACODE_STATE_DIR`/`~/.acode`
before the file is read, and a key in the file cannot move its own location.

```json
{
  "model": "deepseek-v4.1-flash",
  "provider": "opencode-go",
  "provider_base_url": "http://127.0.0.1:4000/go-native",
  "web_allowed_origins": ["http://127.0.0.1:8888"],
  "max_turns": 40, "http_timeout": "10m", "thinking_effort": "high", "ui_rich": true,
  "image_generation_url": "https://images.example.test/v1", "image_generation_model": "gpt-image-1",
  "model_generation_url": "https://models.example.test/v1", "model_generation_model": "tripo-3d",
  "agent_overrides": {"reviewer": {"model": "kimi-k2.7-code", "max_turns": 12}}
}
```

Durations are strings using Go duration syntax (`90s`, `10m`, `2h`); a bare
number is rejected so a unit typo cannot silently mean nanoseconds.

### 2.1 Keys

| Key | Type | Maps to | Notes |
|---|---|---|---|
| `model` | string | `-model` / `ACODE_MODEL` | Required for a new session. |
| `provider` | string | `-provider` / `ACODE_PROVIDER` | `opencode-go` (default) or `unorouter`. |
| `workspace` | string | `-workspace` / `ACODE_WORKSPACE` | Inherited on resume/fork unless explicit. |
| `provider_base_url` | string | `-provider-base-url` / `ACODE_PROVIDER_BASE_URL` | Validated in every layer as http(s) with a host; userinfo and query/fragment are rejected, and a path prefix is allowed. A prefix, not one fixed API base: its scheme, host, and path prefix replace each catalog model route while the remaining model path survives, including a Gemini model resource path; a route whose path already begins with the prefix is not doubled. One value therefore serves every dialect and is re-derived on a model switch. Empty uses each model's catalog URL directly. |
| `models_dev_url` | string | `ACODE_MODELS_DEV_URL` | No flag; HTTPS except loopback HTTP. Used as the default catalog and as best-effort metadata for OpenAI ID discovery without a seed file. |
| `provider_models_url` | string | `ACODE_PROVIDER_MODELS_URL` | No flag. Authenticated catalog endpoint, HTTPS or loopback HTTP. Paths ending in `/model/info` select LiteLLM metadata discovery without a seed. Other paths select OpenAI-compatible ID discovery, such as `/v1/models`, with metadata from `provider_models_file` or best-effort from models.dev. Missing required metadata leaves a model unavailable with a reason. The provider token is sent to the named discovery endpoint, not to models.dev. |
| `provider_models_file` | string | `ACODE_PROVIDER_MODELS_FILE` | OpenAI ID discovery only; environment-only 1 MiB JSON seed file with `version` 1, the selected `provider`, and `models` entries in the SDK catalog schema. Replaces the models.dev seed, requires `provider_models_url`, and rejects unknown members, a provider/ID mismatch, invalid model metadata, or tool calling disabled as config errors (exit 2). |
| `searxng_url` | string | `-searxng-url` / `ACODE_SEARXNG_URL` | `web_search` base URL; empty disables search. Absolute http(s); http only for loopback hosts; no userinfo, query, or fragment; a path prefix is allowed; trailing slashes are trimmed; at most 8 KiB. |
| `web_timeout` | duration | `-web-timeout` / `ACODE_WEB_TIMEOUT` | One `web_fetch` request, including connect, redirects, and body reads. Must be positive and at most 120s; default 30s. Independent of `http_timeout`. |
| `web_fetch_provider` | string | `-web-fetch-provider` / `ACODE_WEB_FETCH_PROVIDER` | `builtin` (default) or `crawl4ai`; selected once at startup with no fallback. |
| `web_fetch_url` | string | `-web-fetch-url` / `ACODE_WEB_FETCH_URL` | Provider endpoint; empty for builtin and required for crawl4ai. Absolute http(s), no userinfo or fragment, at most 8 KiB; loopback and private hosts are allowed. |
| `web_fetch_key` | string | `-web-fetch-key` / `ACODE_WEB_FETCH_KEY` | Optional provider bearer token; sent only to the provider and never logged. Prefer the environment. |
| `web_allowed_origins` | array of strings | `-web-allowed-origins` / `ACODE_WEB_ALLOWED_ORIGINS` | Exact `scheme://host:port` origins that may resolve to loopback, private, or shared address space. Empty (default) keeps the refusal, so a local dev server is reachable only when named here. The flag and environment accept a comma-separated list; every layer is normalized and deduplicated by the SDK parser. Metadata, link-local, unspecified, multicast, documentation, benchmarking, reserved, and IPv4-mapped/NAT64-wrapped addresses stay blocked even for a listed origin. The builtin provider enforces the list on every hop; `crawl4ai` rejects a non-empty list because it cannot, so the pair is a config error. Also gates every `web_render` target. [limits](limits.md) records the row and links the SDK's entry and size caps. |
| `web_render_url` | string | `-web-render-url` / `ACODE_WEB_RENDER_URL` | CDP endpoint for `web_render`: absolute `ws`, `wss`, `http`, or `https` with no userinfo, query, or fragment. Empty keeps the tool registered and it returns `unavailable`. With no `web_allowed_origins` entry it starts and denies every target. In `-batch` and `-ui-json` it also needs `-web-allowed-origins` on the invocation. [web-render.md](web-render.md) owns the behavior. |
| `web_render_key` | string | `-web-render-key` / `ACODE_WEB_RENDER_KEY` | Optional CDP bearer token; sent in the WebSocket upgrade and, when the endpoint is resolved through `/json/version`, in that discovery request; never logged. Requires an endpoint. Prefer the environment. |
| `web_render_timeout` | duration | `-web-render-timeout` / `ACODE_WEB_RENDER_TIMEOUT` | One `web_render` call, from discovery through capture. Must be positive and at most 120s; default 30s. |
| `image_generation_url` | string | `-image-generation-url` / `ACODE_IMAGE_GENERATION_URL` | OpenAI-compatible `generate_image` base URL: absolute http(s), no userinfo, query, or fragment; trailing slashes are trimmed; at most 8 KiB. Empty keeps the tool registered and it returns `unavailable`. A model or key without the endpoint, or an endpoint without the model, is a config error (exit 2) at startup. |
| `image_generation_model` | string | `-image-generation-model` / `ACODE_IMAGE_GENERATION_MODEL` | Provider image model, required with the endpoint; at most 256 bytes; control characters are rejected. |
| `image_generation_key` | string | `-image-generation-key` / `ACODE_IMAGE_GENERATION_KEY` | Optional bearer token sent only to the image provider; at most 4 KiB; control characters are rejected; never logged. Prefer the environment. |
| `image_generation_timeout` | duration | `-image-generation-timeout` / `ACODE_IMAGE_GENERATION_TIMEOUT` | One `generate_image` provider request, including body reads. Must be positive and at most 600s; default 120s. |
| `model_generation_url` | string | `-model-generation-url` / `ACODE_MODEL_GENERATION_URL` | OpenAI-compatible `generate_model` 3D provider base URL: absolute http(s), no userinfo, query, or fragment; trailing slashes are trimmed; at most 8 KiB. Empty keeps the tool registered and it returns `unavailable`. A model or key without the endpoint, or an endpoint without the model, is a config error (exit 2) at startup. |
| `model_generation_model` | string | `-model-generation-model` / `ACODE_MODEL_GENERATION_MODEL` | Provider 3D model, required with the endpoint; at most 256 bytes; control characters are rejected. |
| `model_generation_key` | string | `-model-generation-key` / `ACODE_MODEL_GENERATION_KEY` | Optional bearer token sent only to the 3D model provider; at most 4 KiB; control characters are rejected; never logged. Prefer the environment. |
| `model_generation_timeout` | duration | `-model-generation-timeout` / `ACODE_MODEL_GENERATION_TIMEOUT` | One `generate_model` provider request, including body reads. Must be positive and at most 900s; default 300s. |
| `thinking_effort` | string | `-thinking-effort` / `ACODE_THINKING_EFFORT` | `default` clears. |
| `max_turns` | integer | `-max-turns` / `ACODE_MAX_TURNS` | 0 is unlimited; negative is invalid. |
| `max_total_tokens` | integer | `-max-total-tokens` / `ACODE_MAX_TOTAL_TOKENS` | 0 is unlimited; negative is invalid. Child (delegated) tokens count against it. |
| `max_subagents` | integer | `-max-subagents` / `ACODE_MAX_SUBAGENTS` | Fresh delegated children per run; default 8, 0 is unlimited, negative is invalid. |
| `max_context_tokens` | integer | `-max-context-tokens` / `ACODE_MAX_CONTEXT_TOKENS` | Must be positive; clamped to the model ceiling. |
| `max_output_tokens` | integer | `-max-output-tokens` / `ACODE_MAX_OUTPUT_TOKENS` | 0 unsets the budget; see [request behavior](limits.md#1-cli-input-and-configuration). |
| `session_timeout` | duration | `-session-timeout` / `ACODE_SESSION_TIMEOUT` | 0 means no deadline. |
| `model_timeout` | duration | `-model-timeout` / `ACODE_MODEL_TIMEOUT` | 0 means no harness deadline. |
| `http_timeout` | duration | `-http-timeout` / `ACODE_HTTP_TIMEOUT` | Must be positive; default 15m. Total bound for buffered requests; for streamed requests it bounds the wait for response headers (streamed bodies are bounded by the SDK idle timeout). |
| `catalog_timeout` | duration | `-catalog-timeout` / `ACODE_CATALOG_TIMEOUT` | Must be positive; default 15s. |
| `require_usage` | boolean | `-require-usage` / `ACODE_REQUIRE_USAGE` | Per-run; not inherited. |
| `log_requests` | boolean | `-log-requests` / `ACODE_LOG_REQUESTS` | Records each projected model request as a debug event; `/request` reads it. Every tool result is recorded in the session log regardless; enabling this adds the projected request that carried the conversation. A saved change applies at the next startup. |
| `ui_rich` | boolean | none | TUI initial assistant rendering: `true` is rich markdown, `false` is raw source. Default `true`. Display-only; no session event records it. |
| `ui_expand_all` | boolean | none | TUI initial block fold mode: `true` expands thinking and tool blocks, `false` folds them. Default `false`. `F3` still toggles only the current process. |
| `ui_theme` | string | none | TUI palette: `acode` (default), `solarized-dark`, or `solarized-light`. The Solarized palettes paint the full frame background; `acode` leaves the terminal background alone. Display-only; no session event records it. |
| `agent_overrides` | object | none | Per-agent routing overrides; see §2.2. |

Every config-file key in this table is editable in the TUI `/settings` browser, except
`agent_overrides`, whose per-agent rows are edited in `/agents`; `provider_models_file` is environment-only. The browser
shows the saved value or the current effective value, the winning layer (`file`,
`flag`, `env`, or `current`), and validates the file's own values before each
atomic 0600 replacement. A saved value applies at the next startup; `ui_rich`,
`ui_expand_all`, and `ui_theme` also apply to the current process immediately.
`web_fetch_key`, `web_render_key`, `image_generation_key`, and `model_generation_key`
are never displayed, prefilled, or echoed; each row reports whether it is set.
A partial `web_fetch` pair or generation provider the next startup would reject
is a warning in the browser, not a refused write: fields can be entered in
either order.
`web_allowed_origins` is edited as a comma-separated list; a non-empty list with
`crawl4ai` is refused, including when a flag or environment layer supplies the
other half, because that provider cannot enforce it. A `web_render_key` with no
endpoint is refused on the write, as it is at startup; an endpoint without an
origin is accepted, as it is at startup. Clearing a key or the origin list is
never gated; removing a `web_render_url` is refused while a key the file names,
or a higher layer supplies, would be left with no endpoint, so the file's own
pair is checked as well as the effective mix.
See [commands.md § `/settings`](commands.md#settings).

Deliberately **not** configurable in the file:

| Setting | Why |
|---|---|
| Provider token (`ACODE_PROVIDER_TOKEN`) | A secret does not belong on disk in this harness; keep it in the environment or a secret manager. |
| State directory (`-state-dir` / `ACODE_STATE_DIR`) | It locates the file itself, so it cannot be self-referential. |
| Task, `-task-file`, `-resume`, `-fork`, `-batch`, `-ui-json`, `-ui-size`, `-stream`, `-version`, `-list-models`, `-refresh-models` | Per-invocation inputs: a sticky task or session would be a footgun, and front-end and terminal-action selection is per invocation. |
| Workspace instructions (`AGENTS.md`) | Fixed policy: a new session seeds the workspace-root file into the prompt; no flag, environment variable, or config key disables, repoints, or resizes it ([limits](limits.md) records the cap). |
| Agent definitions | They are files under `<state-dir>/agents/`, not config keys: a definition carries a tool grant and a prompt, and a settings surface must not widen authority without editing a file. The `agent_overrides` object changes only routing settings (§2.2). |
| `ACODE_IMAGE_PROTOCOL` | A terminal capability, not harness configuration. |

A key is validated in its own layer even when a higher layer wins, and cross-field rules are checked on the resolved values.
The generation model and key have no field-level validator, so an overridden bad value is not reported.

The agent directory is derived, not configured. Operator definitions live in
`<state-dir>/agents/*.md`, replacing a role shipped with acode by exact name:
`explore`, `researcher`, `reviewer`, `implementer`, or `task`. A definition is a
strict `key: value` header, a `---` line, and a Markdown prompt body, as in the
shipped files. A definition's `description` names the trigger the parent routes on;
the shipped five are pinned by `cmd/acode/agents_test.go`, including the SDK's 200-byte
cap. The SDK adds `todo` to a fresh child's grant when the parent allows it, and a malformed
file is skipped with one warning and never replaces the shipped role.
There is no `-agents-dir` flag, environment
variable, or config key. The state directory is already the harness-owned,
operator-scoped location, and a workspace-level agent directory would be
repository-controlled prompt material with no trust model. Moving the state
directory moves the definitions with it. `-max-subagents` is the one new
scalar delegation setting because a fan-out guard depends on the operator's
patience and provider plan; per-call concurrency stays at the SDK default of
eight because the current delegate declaration already caps one call at eight,
while the definitions themselves are content and `agent_overrides` (§2.2) only
routes them.

### 2.2 Agent overrides

`agent_overrides` is an optional object keyed by agent name. It changes the
routing settings of a discovered definition without editing the definition
file:

```json
{
  "agent_overrides": {"reviewer": {"model": "deepseek-v4.1-flash", "thinking_effort": "high", "max_turns": 12, "enabled": true}}
}
```

| Field | Type | Meaning |
|---|---|---|
| `model` | string | Child model, resolved through the catalog at spawn time. |
| `thinking_effort` | string | A concrete catalog effort. `default`, an empty value, and an unsupported value are rejected. |
| `max_turns` | integer | Positive cap for that agent's child runs. |
| `enabled` | boolean | `false` keeps the definition visible in `/agents` but makes `delegate` return `not_found`, including for a continuation of that agent. A resumed session keeps the prompt it recorded, so its catalog may still list the name; the tool still rejects it. |

Precedence is override → definition file → parent run's model and effort. Only
these four routing settings are overridable: a `tools`, prompt, or unknown key
inside an entry is an unknown member and a config error, because the definition
file owns the grant and the prompt and a settings surface must not widen
authority. A model override without `thinking_effort` resets the child to the
new model's default effort; the definition's effort does not carry across a
model change. A continued child keeps the model, effort, prompt, and tool grant
it recorded; `enabled` and `max_turns` still apply to its new run.

An override must satisfy the shape rules: at most 32 entries, a 64-byte
`[a-z][a-z0-9-]*` name, a non-empty model of at most 200 bytes, a valid 32-byte
effort, and a positive `max_turns`. A shape violation is a config error (exit
2) naming the agent and key on every invocation. The discovered-name check runs
when the TUI loads the catalog, because that is where definitions exist; batch
mode loads no definitions and records a root grant without `delegate`, so it
validates only the shape. Model existence and effort support are resolved when
a child starts, so an unknown or unusable model is a per-task `invalid_args`
report rather than a process exit; the catalog may be unavailable offline.

Overrides apply to the next process. The process keeps the catalog it loaded at
startup, so a saved setting changes neither a child in flight nor a new run
started in the same process; the next process applies the effective values.
`/agents` shows the saved values immediately and is the writer for this object:
it re-reads the active config file, rewrites it atomically through a 0600
same-directory temporary file and `rename`, preserves every other key, and
leaves the previous file intact on failure. `/settings` uses the same writer for
every other scalar key and applies the display preferences to the current
process immediately; its other saved values are used at the next startup. The
active path is `-config`/`ACODE_CONFIG`, default `<state-dir>/config.json`; a
path inside the workspace is refused, because operator settings must not become
repository-controlled state, and `-config ""` disables the file, so both
browsers report that settings cannot be saved.

## 3. Environment variables

| Variable | Maps to |
|---|---|
| `ACODE_CONFIG` | `-config` |
| `ACODE_MODEL` | `-model` |
| `ACODE_PROVIDER` | `-provider` |
| `ACODE_WORKSPACE` | `-workspace` |
| `ACODE_STATE_DIR` | `-state-dir` |
| `ACODE_PROVIDER_TOKEN` | No flag; in memory only. |
| `ACODE_PROVIDER_BASE_URL` | `-provider-base-url` |
| `ACODE_MODELS_DEV_URL` | No flag. |
| `ACODE_SEARXNG_URL` | `-searxng-url` |
| `ACODE_WEB_TIMEOUT` | `-web-timeout` |
| `ACODE_WEB_FETCH_PROVIDER` | `-web-fetch-provider` |
| `ACODE_WEB_FETCH_URL` | `-web-fetch-url` |
| `ACODE_WEB_FETCH_KEY` | `-web-fetch-key` |
| `ACODE_WEB_ALLOWED_ORIGINS` | `-web-allowed-origins` |
| `ACODE_WEB_RENDER_URL` | `-web-render-url` |
| `ACODE_WEB_RENDER_KEY` | `-web-render-key` |
| `ACODE_WEB_RENDER_TIMEOUT` | `-web-render-timeout` |
| `ACODE_IMAGE_GENERATION_URL` | `-image-generation-url` |
| `ACODE_IMAGE_GENERATION_MODEL` | `-image-generation-model` |
| `ACODE_IMAGE_GENERATION_KEY` | `-image-generation-key` |
| `ACODE_IMAGE_GENERATION_TIMEOUT` | `-image-generation-timeout` |
| `ACODE_MODEL_GENERATION_URL` | `-model-generation-url` |
| `ACODE_MODEL_GENERATION_MODEL` | `-model-generation-model` |
| `ACODE_MODEL_GENERATION_KEY` | `-model-generation-key` |
| `ACODE_MODEL_GENERATION_TIMEOUT` | `-model-generation-timeout` |
| `ACODE_THINKING_EFFORT` | `-thinking-effort` |
| `ACODE_MAX_TURNS` | `-max-turns` |
| `ACODE_MAX_TOTAL_TOKENS` | `-max-total-tokens` |
| `ACODE_MAX_SUBAGENTS` | `-max-subagents` |
| `ACODE_MAX_CONTEXT_TOKENS` | `-max-context-tokens` |
| `ACODE_MAX_OUTPUT_TOKENS` | `-max-output-tokens` |
| `ACODE_SESSION_TIMEOUT` | `-session-timeout` |
| `ACODE_MODEL_TIMEOUT` | `-model-timeout` |
| `ACODE_HTTP_TIMEOUT` | `-http-timeout` |
| `ACODE_CATALOG_TIMEOUT` | `-catalog-timeout` |
| `ACODE_REQUIRE_USAGE` | `-require-usage` |
| `ACODE_LOG_REQUESTS` | `-log-requests` |

An **empty** variable means unset, so the config file below it applies. A
malformed endpoint or timeout names the variable; a generation model or key is
named once the provider resolves, and no malformed value falls through.

## 4. Which limits are worth configuring

[limits.md](limits.md) is the single source for values. Most entries are safety
ceilings that should stay fixed, but these are operationally worth a flag,
environment variable, or config key because a reasonable value depends on the
deployment, the provider plan, or the task:

| Limit | Why it is worth configuring | Layer |
|---|---|---|
| **HTTP, model-call, and session timeouts** (15m / none / none) | The HTTP bound is the single most useful transport knob: a smaller value fails a stalled buffered request fast, while a per-attempt harness deadline retries a stalled turn and a wall clock caps an unattended run regardless of turns or tokens. For streamed requests the HTTP timeout bounds only the wait for response headers, so use the model call timeout for a streamed per-call total. | flag, env, config |
| **Turn, total-token, context, and output budgets** (unlimited / catalog / unset) | A spend guard for CI or an automated sweep; lower the context for a small model or pin an output budget for reproducibility. | flag, env, config |
| **Catalog request timeout** (15s) | Mirrors and offline/air-gapped setups need a different bound. | flag, env, config |
| **Catalog URL** (`models.dev`) | Test and mirror override. | env, config |
| **SearXNG base URL** (unset) | The self-hosted search backend differs per operator; unset disables `web_search`. The URL is validated, and only loopback instances may use HTTP. | flag, env, config |
| **Web request timeout** (30s) | A web fetch is not a model generation; the 15-minute provider timeout is wrong for it. The 120s ceiling keeps a single tool call bounded. | flag, env, config |
| **Web fetch provider and endpoint/key** (`builtin` / unset) | A JavaScript-heavy page needs an operator-run renderer: `builtin` keeps everything in-process, while `crawl4ai` delegates rendering and moves the target egress boundary to the provider. The Crawl4AI host and token differ per deployment; the endpoint is required only for that provider, and the key belongs in the environment where possible. | flag, env, config |
| **Web render endpoint/key/timeout** (unset, unset, 30s) | The sidecar address, its token, and the call bound are deployment facts, and an unset endpoint keeps the tool registered but unusable. | flag, env, config |
| **Web fetch allowed origins** (none) | A local dev server needs its exact origin named by the operator, while the default refusal of loopback, private, and shared addresses stays in force. The list is never widened by model input or fetched content. | flag, env, config |
| **Image and model generation endpoint/model/key/timeout** (unset, unset, unset, 120s / 300s) | The OpenAI-compatible `generate_image` and `generate_model` providers are deployment facts; the model is required with the endpoint, the key belongs in the environment where possible, and an unset endpoint keeps the tool registered but unusable. | flag, env, config |
| **Model, provider, base URL, workspace, and thinking effort** (effort unset) | The everyday selectors, plus a per-model reasoning effort an operator reuses across runs. The base URL is a prefix that keeps each catalog model path, so one value serves every dialect. | flag, env, config |

Intentionally **not** configurable. Each is a container-format or protocol
invariant; changing one changes what the harness means, not how it is deployed:

- Provider response body 1 MiB, error body 4 KiB, SSE event 4 MiB, total stream
  8 MiB, assembled response 1 MiB. A larger response is a protocol error, and
  the parser, not a knob, owns that boundary.
- Tool result caps (`read_file` 60 KiB / 2,000 lines, `search` 60 KiB / 200
  results, `run_command` 64 KiB, `read_image` 2 MiB / 16 megapixels per source
  and 2048 px / 512 KiB delivered) and the `run_command` 120s default with its
  600s ceiling. These shape the model-visible transcript; an operator-tunable
  transcript cap would change replay semantics.
- `web_search` response 2 MiB, results default 5 / max 10, output 60 KiB,
  snippet 1,200 characters, and the fixed 15-second search timeout. One
  SearXNG request per tool call; no retry, pagination loop, or caching.
- `web_fetch` body 2 MiB, header 64 KiB, 5 redirects, 8 KiB URL, 60 KiB text
  page, and the 16 MiB Crawl4AI response cap. These are transcript and safety
  boundaries; `web_timeout` is the configurable part.
- Session line 4 MiB, session schema version, cache version 4, file modes
  0600/0700, and the retention policy (none).
- Transport attempt budget (5), retry backoff, `Retry-After` cap, and the
  context-overflow retry count.
- TUI display caps, `-ui-json` frame caps and protocol version.

The distinction is deliberate: a value is configurable when two competent
operators could reasonably choose differently for the same binary. A value that
defines the wire format, the replay contract, or a display-only safety cap is
not.

## 5. Inspecting the effective configuration

The batch startup log line records the resolved values: `http_timeout_ms`,
`search_configured`, the fixed `search_timeout_ms`, the allowlist size as
`web_allowed_origins`, `web_render_configured`, `web_render_host`,
`web_render_timeout_ms`, `web_render_approved`, `image_generation_configured`,
`image_generation_host`, `image_generation_timeout_ms`, `model_generation_configured`,
`model_generation_host`, `model_generation_timeout_ms`, and `config` (the
resolved path, or `none` when disabled). It deliberately does not log the
SearXNG URL, the render or generation endpoint or key, or the allowed origins.
The TUI details overlay shows the run timeouts; `/settings` shows every
config-file key with the winning layer and edits them through the atomic writer;
`acode -h` lists the environment variables and the precedence order.
