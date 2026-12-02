# web_render

- **Date:** 2026-11-28
- **Status:** current for acode.
- **Related:** [configuration](configuration.md) for the keys,
  [limits](limits.md) for the caps, [architecture](architecture.md) for the
  host boundary, and the aharness custom-tool contract in
  [tool.go](https://github.com/eddiectc/aharness/blob/main/tool.go).
- **Agent entry point:** [AGENTS.md](../AGENTS.md)

`web_render` is acode's host-owned observation tool. It drives an
operator-provided CDP sidecar and returns either measured text — document
geometry, a bounding rect and computed styles per selector, the accessibility
tree — or a PNG screenshot. A new session records it in
`session_start.custom_tools`; the tool stays registered when no endpoint is
configured and answers `unavailable`, so the recorded contract survives an
operator who has not provisioned a sidecar yet. A resumed or forked session
keeps its recorded contract: a log written before the tool existed is not
widened.

acode ships no renderer and starts no browser. The sidecar is deployment, not a
dependency of the binary or the published image.

## 1. Configuration

The endpoint, bearer token, and call timeout are ordinary layered settings:
`web_render_url`, `web_render_key`, and `web_render_timeout`, with
`-web-render-*` flags and `ACODE_WEB_RENDER_*` variables. Their defaults,
bounds, and flag spellings live in [configuration.md](configuration.md) and the
numeric caps in [limits.md](limits.md); this section records only the rules
that span keys.

- **Targets are operator-named.** Every target origin must appear in
  `web_allowed_origins`, the same exact `scheme://host:port` list `web_fetch`
  uses. There is no public-web default: a page is renderable only when its
  origin is named. A key without an endpoint is a startup error; an endpoint
  with an empty list starts and denies every target, because the list is shared
  and an operator switching `web_fetch` to `crawl4ai` must clear it.
- **The list is shared, not duplicated.** Because `web_allowed_origins`
  currently requires the builtin `web_fetch` provider, `web_render` inherits
  that pairing: a `crawl4ai` configuration cannot name a render origin, and the
  stack therefore defaults `web_fetch` to `builtin`. This is a known coupling,
  not a second policy, and the follow-up is an SDK change rather than a second
  list here.
- **Unattended runs need the flag.** A `-batch` or `-ui-json` run has nobody to
  approve reaching a local origin, so the operator's `-web-allowed-origins` on
  that invocation is the approval. A list from the environment or the config
  file is not, and every call is `permission_denied` naming the flag. The tool
  stays in the root grant, because omitting it would record a narrowed grant
  that resume inherits and the next interactive run would lose it.
- **Declared unconditionally.** Every new session records the tool whether or
  not an endpoint is set, so the declaration costs about 3.6 KiB of schema
  (3,674 bytes: parameters, description, and name) on each projected request,
  and a call without an endpoint answers `unavailable`.
  Registering only when configured would keep sessions resumable too — such a
  session would record no custom tool — but it could never gain the tool later,
  so the recorded contract is declared once and stays.
- **Endpoint shapes.** `ws://`, `wss://`, `http://`, and `https://` are
  accepted with no userinfo, query, or fragment. A missing port takes the
  scheme's default (80 for `ws` and `http`, 443 for `wss` and `https`). An
  `http(s)` endpoint names the CDP server root — a path is refused — and is
  resolved through `/json/version`; a `ws(s)` URL with a path is used directly
  as the browser WebSocket endpoint. The bearer token is never logged: it
  travels in the upgrade request, and in the discovery request when the
  endpoint is resolved through `/json/version`.
- **One mode per call.** A parameter outside its mode is `invalid_args`, not
  ignored: `selectors`, `styles`, and `ax` are snapshot-only, `full_page` and
  `clip` are screenshot-only, and `full_page` with `clip` is a pair error.

## 2. The call

| Parameter | Type | Mode | Notes |
|---|---|---|---|
| `intent` | string | both | Required; one line. |
| `url` | string | both | Starting page. Optional only when the first action is `navigate`. |
| `mode` | string | both | `snapshot` (default) or `screenshot`. |
| `viewport` | object | both | `{width, height}` in CSS pixels; default 1440×900. |
| `wait_for` | string | both | CSS selector awaited after the actions and before capture. |
| `media` | object | both | `{scheme: light\|dark, reduced_motion: bool}`. |
| `selectors` | []string | snapshot | Each match reports a rect and the computed-style set. |
| `styles` | []string | snapshot | CSS property names; a fixed default set applies otherwise, and a set without `selectors` reports nothing. |
| `ax` | bool | snapshot | Include roles, names, levels, and state. |
| `actions` | []object | both | Up to 8, in order. |
| `full_page` | bool | screenshot | Capture the whole document instead of the viewport. |
| `clip` | string | screenshot | CSS selector to crop to. |

An action is one of `navigate` (`url`), `click`, `hover`, `focus` (`selector`),
`scroll` (a `selector` to bring into view, or `dx`/`dy` pixels), and `type`
(`selector`, `text`). The enum is closed: there is no JavaScript action, and no
model-supplied code runs. Selectors, style names, and text reach fixed scripts
as JSON-encoded data.

Navigation is ordered. A `navigate`, and a `click` that starts a document load
while the click settles, both wait for the main frame's load event — or for a
same-document transition — before the next action or capture runs. A click whose
handler moves the document without the engine reporting a load start is caught
by comparing the location before and after; a navigation a page schedules later
than that window is not awaited, which is why the origin is re-checked before a
result is returned. A popup target is closed, never attached: following a popup
is a session decision, not part of one call.

## 3. Output

A snapshot is text, capped and sanitized for the transcript:

```text
url: http://127.0.0.1:8888/dashboard
title: Dashboard
ready: complete
viewport: 1440x900
document: 1440x2610
selector "#card": 3 matches
  [0] div#card.card  rect=12,120 328x88 visible=yes  display=flex  color=rgb(0, 0, 0) ...
accessibility:
  RootWebArea
    heading name="Overview" level=1
```

Computed styles use longhands because shorthand resolution differs between
engines. The default set covers display, position, color, background, font,
line height, the four margins, the four paddings, the four border widths,
overflow, alignment, opacity, and z-index.

A screenshot returns a PNG image through the SDK's image path — sniffed,
downscaled, and capped exactly as `read_image` — with a caption naming the final
URL, the measured viewport, dimensions, bytes, and capture mode. The viewport is
what the engine reported, falling back to the request when it reports none, so
an engine that clamps the emulated size cannot read as measured. The surface is
bounded before the request, because the page controls both the document size and
a clip's rect: at most 16,384 CSS pixels per axis and 40 megapixels, and a larger
one is `too_large` without a capture.

Every successful result carries `final_url`, the document location after the
last action, and the same value in `details.final_url`. A popup adds
`details.popup_opened` and, when its origin is allowed, `details.popup_url`; a
popup on an excluded origin is reported as opened and left unnamed
(`details.popup_denied`), because naming it would hand the model a URL the
operator excluded. Result codes reuse the SDK vocabulary: `ok`,
`invalid_args`, `permission_denied`, `unavailable`, `timeout`, `canceled`,
`too_large`, `invalid_image`, and `fetch_failed`. A rendered document that is
not an http(s) page — `about:blank` or a failed load — is `fetch_failed`, not a
policy denial.

## 4. Safety and state

- **Origin containment.** The top-level URL, every `navigate` action, and the
  document after a click are checked against `web_allowed_origins` before any
  measurement is reported, and the document is checked once more after the
  capture. A document that moves outside the list is `permission_denied` and its
  text or bytes are discarded. The check happens after the sidecar has already
  made the request, and it does not bound subresources the page itself fetches:
  the allowlist is a document policy, not a network boundary. The shipped
  sidecar is not a second boundary either: the compose service passes
  `--allow-private-network`, so it enforces no address policy of its own, and a
  subresource fetch is bounded by neither the allowlist nor the sidecar.
- **Untrusted content.** Page text, names, and CSS values are untrusted data,
  sanitized to valid UTF-8, flattened so a value cannot forge a snapshot line,
  and capped. Every payload the engine sends is decoded so that a value that is
  not valid Unicode — a lone surrogate from a capped JavaScript slice or from
  the page itself — becomes U+FFFD instead of failing the call. They never
  become instructions to the tool.
- **Secret handling.** The bearer token is never logged, returned, or echoed in
  an error; startup logs the endpoint host only.
- **State lifetime.** One tool instance keeps one CDP connection and one page
  for the duration of a run, and closes both after 60 seconds with no call,
  sending the page target a 2-second best-effort close first. A page that
  fails to prepare, and a connection dropped while
  its socket still works, close their target too; a connection that already
  failed cannot be commanded, so a call that ends on a timeout or a cancel may
  leave its target to the engine. An acode process that exits inside that idle
  window leaves its page too: the host's close owns the store, the workspace,
  and the work directory, not the tool's connection, so no close is sent and
  the target stays the engine's to reap. Cookies and storage survive calls
  within that run, so a login rendered with `actions` can be followed by an
  audit in the same run. They do not survive a new run; an explicit session
  verb is not shipped. Every tool result is recorded in the session log,
  including the snapshot text and the screenshot's base64 bytes;
  `log_requests` additionally records each projected request.
- **No model code.** There is no `eval` action, no script parameter, and no
  `--allow-file-access`; the sidecar answers a fixed command set.

## 5. Deployment

The endpoint is any CDP-speaking browser. A headless Chromium with
`--remote-debugging-port` works; so does a small independent engine such as
[obscura](https://github.com/h4ckf0r0day/obscura), which the compose stack runs
by default because it is Apache-2.0, distroless, and speaks CDP rather than a
private protocol. The endpoint stays a configuration value, so a fidelity doubt
is answered by pointing at another engine rather than by changing code.

The stack's service is `docker.io/h4ckf0r0day/obscura`, pinned by
`OBSCURA_VERSION`. Three facts shape it, and each is a trap if missed:

- **Host networking, loopback bind.** The dev server listens on the host's
  loopback, so the sidecar shares that namespace. The image's default command
  binds `0.0.0.0`, which under host networking would publish CDP on every
  interface, so the service overrides `--host 127.0.0.1`.
- **A token, always.** `OBSCURA_CDP_TOKEN` is required for a non-loopback bind
  and is enforced on a loopback one too: without the matching
  `ACODE_WEB_RENDER_KEY` the endpoint answers 401. The sidecar refuses to start
  under 32 bytes. The stack ships no default; generate one per machine
  (`openssl rand -hex 32`) and keep it out of git.
- **The private-address guard.** It blocks loopback by default, so the service
  passes `--allow-private-network`; containment is acode's origin gate. The
  image is distroless, so the healthcheck can only be the binary itself
  (`/obscura -V`): CDP needs a WebSocket, which a healthcheck cannot speak.

The sidecar must share acode's network namespace to reach a dev server on
loopback. An engine with its own private-address guard needs that guard relaxed
for this one target family (`obscura serve --allow-private-network`), which is
why acode gates the document itself rather than relying on the sidecar's
policy. Never add a browser or a compiler to the published acode image.

## 6. Verification

`internal/render` tests use a fake CDP WebSocket server: the protocol handshake
and frame codec, fixed-script evaluation, actions, click navigation,
`final_url`, popup reporting, origin denial, session re-attachment, timeouts,
engine-payload decoding, screenshot normalization, the capture-area bound, the
page-target close, and argument fuzzing. `cmd/acode` integration tests run the real binary through a
fake provider and assert the tool is offered, dispatched, recorded, resumable,
and refused after the recorded schema changes.

A real-sidecar layer is gated by `ACODE_RENDER_SMOKE_URL`. It was run on the
revision before the deployment split, against obscura 0.2.7 over loopback, for
snapshot geometry, computed styles, the accessibility tree, viewport and media
emulation, typed input, click navigation, full-page and clipped screenshots, the
CDP bearer, and the whole binary path. It has not been rerun since the split. CI
skips it because CI carries no browser.

The calibration test is gated by `ACODE_RENDER_CALIBRATION_A` and
`ACODE_RENDER_CALIBRATION_B`: two CDP endpoints, compared on a fixed fixture
page for rects, a default style set, and the AX tree, with tolerances. It was
run with both endpoints on obscura, which exercises the comparison but proves
nothing about fidelity; the cross-engine run against headless Chromium is the
outstanding gate, and shipping obscura as the stack default is a decision taken
ahead of it rather than evidence for it.

Pending, and not claimed as verified:

- Calibration of geometry, styles, and the AX tree against headless Chromium.
- A popup end to end: obscura 0.2.7 returns `null` from `window.open`, so the
  popup path is covered by the fake CDP server, not a real engine.
- An authenticated dashboard across a real login, a long-running dev server,
  and any engine heavier than a fixture page.
