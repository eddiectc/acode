# acode code review

- **Date:** 2026-11-30
- **Status:** normative for how a change is reviewed
- **Applies to:** every pull request, whether a person or an agent wrote it
- **Related:** [definition of done](definition-of-done.md) (completion),
  [release §3](release.md#3-pull-requests) (PR mechanics), [coding standard
  §8](coding-standard.md#8-tooling-and-review-gates) (the gate), [writing
  standard §7](writing-standard.md#7-issues-and-pull-requests) (the PR
  description), and the [reviewer agent](../cmd/acode/agents/reviewer.md)

`make dod` proves the tree builds, its checks pass, and the code is formatted. It
cannot say whether the change is the one that was wanted. Review is the judgement
a gate cannot make, and this document owns how it is run. It restates no gate, no
completion item, and no PR mechanic: those keep their homes.

This document is normative for a change here. The [aharness review
standard](https://github.com/eddiectc/aharness/blob/main/docs/review-standard.md)
applies to changes to the SDK module only, so where the two disagree about an
acode pull request, this one wins.

## 1. Two rules carry the rest

- **A green gate is not a review.** A passing `make dod` means the checks ran.
  It does not mean the behavior is wanted, the diff is minimal, or the test
  asserts the right thing. A merge whose only evidence is a green gate is
  unreviewed.
- **The author is not the reviewer.** A second review in the session that wrote
  the change does not beat a single pass and finds less than a fresh review of
  the same code, and a model asked to judge its own output is not a reliable
  safety net ([§6](#6-evidence)). The evidence does not show that a fresh review
  is sufficient; it shows that a same-session one adds little. The reviewer
  therefore MUST be a different context — another person, or an agent started
  fresh that did not author the diff. Whoever directed the agent that wrote a
  change is that change's author and does not count toward its reviewers.

Neither rule can be enforced by tooling, so review is where they hold or fail.

## 2. Size

Review is bounded by attention, and attention degrades with the size of the
diff. Recent changes here cluster near a few hundred changed lines across a
handful of files; the outliers are one 42-file feature and one file split that
moved 1,500 lines. The sources in [§6](#6-evidence) put the practical limit near
400 changed lines and 10 files.

- **The size is stated when the change opens, not discovered in review.** The
  pull request gives the changed lines and files against the base, filled from
  `make review-size`; the number is a copy, not a guess.
- At 400 changed lines or 10 files, whichever comes first, the author SHOULD
  state the reading order in the pull request and the reviewer SHOULD name what
  it did not read.
- Past roughly 1,000 lines, split the change. Splitting follows the commit rule
  in [release §2](release.md#2-commits).
- **Ask for the split before line review, not after it.** When the change is
  over the split threshold, the reviewer asks for the split, and the round ends
  on that decision ([§7](#7-rounds)) rather than carrying the split as one
  finding among many.
- A pure move, a rename, or checked-in golden data does not count, and SHOULD be
  reviewed as one mechanical pass, apart from the behavior it carries.

A large diff is not a defect on its own. An unread one is.

## 3. What a review must produce

- **Anchor a code finding to file and line**, quoting the code it is about.
  Anchor a process finding to the rule it breaks and the section that carries
  it. A finding anchored to neither is an opinion.
- **Check the author's claims first.** What the description says is fixed,
  verified, or covered by a test is the first thing read, not the premise to
  build on.
- **Say what was not covered.** An empty finding set means the reviewer found
  nothing within a stated scope, never that nothing is there.
- **Label every finding, and keep the list short.** `blocking:` and `issue:`
  prevent merge and carry the command that shows the wrong result, while
  `suggestion:`, `question:`, and `nit:` do not; a finding whose check was not
  run is a `question:`. A style preference is a `nit:` and never shares a
  section with a correctness finding. Cap a review at about ten findings and
  report the rest as one pattern with two examples.
- The bar is that the change improves the code, not that it is perfect. A
  reviewer MAY approve with open nits and MUST NOT approve with an unaddressed
  correctness finding.

## 4. Review by an agent

The shipped reviewer role
([agents/reviewer.md](../cmd/acode/agents/reviewer.md)) is the agent review.
Run it in a fresh session. Its grant includes the shell, so it settles a claim
by running the narrowest check; read-only there constrains the diff, not the
shell, and it never edits the diff, commits, pushes, rebases, force-pushes,
resolves a thread as fixed, or approves.

- **Do not spend agent review on what a rule already catches.** The gate in
  [coding standard §8](coding-standard.md#8-tooling-and-review-gates) runs the
  mechanical checks; repeating them in a reply costs a run and buries the part
  that needs judgement.
- **Give it the changed files and their callers, not only the diff.** A reviewer
  that sees only changed lines cannot judge cross-file or contract impact, which
  is the class of defect the gate leaves behind.
- **A second or third round gets the input [§7](#7-rounds) defines.**
- **A suggestion is a hypothesis.** Agent-proposed changes are adopted at a
  markedly lower rate than human ones, over half of the unadopted ones were
  wrong or fixed another way, and the adopted ones grow code more than a human
  proposal does ([§6](#6-evidence)). Confirm an agent finding against the code
  before acting on it.
- **Agent review is a screening layer, not the decision.** Reviews that involve
  agents reach a decision faster without being better. A person stays
  accountable for the merge ([README](../README.md)).

## 5. Drift, and what needs a person

Reviewers of agent code approve more and comment less as they gain experience
with it: replayed over seven months of agent pull requests, approval rose while
inline comments fell and queue time grew ([§6](#6-evidence)). The countermeasure
is a rule, not vigilance:

- Read before approving, and never approve from the description.
- Treat a change to the gate itself, the agent definitions, or `go.mod` as
  higher risk than its size suggests: it can weaken every later review, so a
  person reads it and an agent review alone does not clear it.

## 6. Evidence

Dated, and summarized in the section that cites it; the claims are listed so
they can be checked. Vendor posts are marked, and their numbers are
associations, not causes.

| Claim | Source |
|---|---|
| A fresh-context review beats a second review in the same session (F1 28.6% vs 21.7%, p<0.001), but was not significantly better than a single same-session review: fresh context removes one failure mode, it does not make review reliable | [Cross-Context Review](https://arxiv.org/abs/2603.12123), 2026-03 |
| A model asked to judge whether its own output preserved behavior is not a reliable safety net | [Articulate but Wrong](https://arxiv.org/abs/2605.21537), 2026-05 |
| Across 400 repeat reviewers and 11,429 reviews over seven months, approval of agent pull requests rose from 30.1% to 36.8% while inline comments fell 22% and review latency rose 3.5x | [Habituation at the Gate](https://arxiv.org/abs/2606.22721), 2026-06 |
| Across 278,790 review conversations in 300 projects, human reviewers give feedback that agents do not, agent suggestions are adopted far less often, over half of the unadopted ones were wrong or fixed another way, and the adopted ones raise complexity and code size more than human suggestions do | [Human-AI Synergy in Agentic Code Review](https://arxiv.org/abs/2603.15911), 2026-10 |
| Across 1.02M pull requests in 207 projects, agent-involved review is faster without being higher quality; the human-agent collaboration pattern explains efficiency more than the tooling does | [Human-Centric to Agentic Code Review](https://arxiv.org/abs/2607.13196), 2026-07 |
| Defect detection falls past roughly 400 changed lines, and 400 lines or 10 files is the point to plan the read; AI-assisted pull requests are larger and wait longer for a first review | [CodeRabbit](https://www.coderabbit.ai/guides/code-review-best-practices-for-ai-generated-code), vendor, citing LinearB 2026 and Finster |
| Around 100 lines is a reasonable change, around 1,000 is too large, and a reviewer may return a change for size alone | [Google engineering practices](https://google.github.io/eng-practices/review/developer/small-cls.html) |
| Verify each finding against the code it cites before it reaches a person, and read an empty finding set as "not found", not "not there" | [AWS gated review pipeline](https://aws.amazon.com/blogs/devops/building-a-gated-review-pipeline-for-ai-coding-agents-on-aws/), 2026-11, vendor blog |
| Capping review at three rounds and focusing later rounds on the new changes raised the share of pull requests passing after one round from 65% to 78% and cut those needing five or more from 8.9% to 1.5% | [Anthropic review process](https://www.infoq.com/news/2026/11/claude-code-review/), 2026-11, trade press |
| Reviewers accept a repair of the reported problem while a surviving vulnerability goes unnoticed | [AFCRA](https://arxiv.org/abs/2610.05399), 2026-10 |

## 7. Rounds

A round is one reviewer's pass at a pull request, and it ends in a decision:
approve, request changes, split, or close. A person makes that decision; an
agent's round ends when it posts its findings
([§4](#4-review-by-an-agent)). "Still looking" is not a state; a round that ends
without a decision has spent a read and left the loop open.

- **Cap a pull request at three rounds.** After the third, stop line review and
  narrow the diff, split it, or take the design back to the issue. The cap is a
  cost bound, not a claim that findings run out: capping at three and reading
  only the new changes is what shortened the loop where it was measured
  ([§6](#6-evidence)).
- **A later round reviews the delta and the open findings.** Take the commits
  since the last round and the `blocking:` and `issue:` findings still open, say
  for each whether the code resolves it, and do not re-read what an earlier
  round settled, except the callers and contracts the rewritten lines touch. A
  fix is not a resolution: the rewritten lines are a first read, not a reply,
  and a reply that argues without evidence is not an answer ([§6](#6-evidence)).
- **Every round uses the labels and the ten-finding cap in
  [§3](#3-what-a-review-must-produce)**, so a finding carries its severity where
  it is written.
