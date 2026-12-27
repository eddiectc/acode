# acode documentation map

This directory holds current reference. The root [README](../README.md) is the
user-facing entry point; it describes shipped features and does not index
history. Prospective work lives in the issue tracker, not in this tree.

acode is the application layer over the [aharness SDK](https://github.com/eddiectc/aharness).
SDK structure, loop, model, tool, session, and public API contracts live in the
aharness repository and are not duplicated here, including its own build plans
for the library facade, model discovery, thinking effort, subagent, web tools,
and limits.

## Where a document belongs

1. **Current reference** — describes behavior that must be true on `main`
   today. Lives in `docs/`. Update it in the same change as the code.
2. **Prospective work** — scope, decisions, contract deltas, milestones, and
   open questions for an initiative that does not ship yet. Lives in one issue
   in the tracker, never a file in this tree.
3. **Research** — dated evidence and recommendations. acode currently has no
   app-specific research snapshot; SDK research lives in aharness.

## Precedence

- [coding-standard.md](coding-standard.md) wins on Go practice.
- [writing-standard.md](writing-standard.md) wins on prose.
- [review.md](review.md) wins on how a change is reviewed; it restates no gate,
  completion item, or PR mechanic.
- The current reference documents win on app structure, runtime contracts,
  numeric limits, and shipped surface: [architecture.md](architecture.md),
  [configuration.md](configuration.md), [limits.md](limits.md),
  [tui.md](tui.md), [commands.md](commands.md), and
  [testing-strategy.md](testing-strategy.md).
- An issue records intent and open questions; it never overrides the current
  reference. Where they disagree, the reference wins.
- [definition-of-done.md](definition-of-done.md) applies to every task,
  documentation change, and research document.

## Index

### Current reference

| Document | Defines |
|---|---|
| [architecture.md](architecture.md) | App package layout, host composition, modes, exit codes, and the SDK boundary |
| [configuration.md](configuration.md) | Flag > environment > config file > default precedence, the JSON config file, and environment variables |
| [coding-standard.md](coding-standard.md) | Normative Go practice, dependencies, testing, and §8 review gates |
| [commands.md](commands.md) | Shipped slash commands: invocation, autocomplete, arguments, key equivalents, scope, and `-ui-json` mapping |
| [container.md](container.md) | The compose stack and its launcher scripts, the published image, mounts, user mapping, secrets, network modes, and image builds |
| [definition-of-done.md](definition-of-done.md) | Normative completion checklist for every change |
| [isolation.md](isolation.md) | The execution boundary, the bubblewrap launcher, and when to use a container or VM |
| [limits.md](limits.md) | CLI, input, TUI, and `-ui-json` caps; SDK-owned caps link to aharness |
| [release.md](release.md) | Branch model, commit wording, pull-request gating, continuous integration and image publishing, and release tagging |
| [review.md](review.md) | How a change is reviewed: reviewer independence, review size, what a review must produce, review by an agent, rounds, and the evidence for each rule |
| [testing-strategy.md](testing-strategy.md) | Config, integration, TUI/headless, fuzz, manual smoke layers, and test-writing rules |
| [web-render.md](web-render.md) | The `web_render` host tool: configuration, call contract, output, safety, deployment, and verification |
| [tui.md](tui.md) | Shipped TUI modes, keys, display behavior, `-ui-json` protocol, and verification status |
| [writing-standard.md](writing-standard.md) | Normative prose: one home per fact, line budgets, code comments, commits, issues, and pull requests |

## Docs check

`make docs-check` verifies that relative links and image targets in repository
Markdown files resolve, that every number in a `limits.md` cap row's value cell
matches the constant or computed value that defines it, and that every masked
setting is named in the `limits.md` row that documents masking. A value cell
whose number the tree does not define must name why, so a new one cannot land
unchecked. Code fences are ignored so examples are not treated as links. `make
dod` runs this check as part of the full automated definition-of-done set.
