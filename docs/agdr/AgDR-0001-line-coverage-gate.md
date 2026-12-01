---
id: AgDR-0001
timestamp: 2026-12-01T16:45:00Z
agent: chief-of-staff
model: kimi-k2.7-code
session: 1cfc28d4-31a9-4681-85cd-632be5b6db8a
trigger: user-prompt
status: executed
category: architecture
---

# Line-coverage gate: separate workflow, domain ratchet at 78%

> In the context of adding line-coverage reporting to CI (#224), facing a measured domain baseline of 78.1% against the ticket's 80% target, I decided to gate `core/` + `engine/` at a committed 78% ratchet in a dedicated `line-coverage` workflow to block regression from day one, accepting a duplicate full-suite run per PR and an explicitly documented deviation from 80%.

## Context

The 2026-12-01 handover found a strong test surface (728 `_test.go` files, strict all-green test-gate, `-race` in lint.yml, capability coverage-matrix) but no line-coverage number. Measured on origin/main `e68f0430`: domain (`core/` + `engine/`) = 78.1% (25562/32737 statements), module total = 72.7% (44950/61859). Ticket #224 targets 80% but explicitly allows a documented deviation (AC-2). A threshold above the baseline would retro-block every PR, including unrelated work.

## Options Considered

| Option | Pros | Cons |
|--------|------|------|
| 80% flat, blocking | Matches ticket target literally | Baseline is 78.1% -- every PR goes red until ~2pt of domain tests land; pressures authors into coverage theater |
| Ratchet at 78, documented deviation | Blocks regression today; raising to 80 is a one-line reviewed diff; AC-2 permits it | Target not met on day one; relies on discipline to keep raising |
| Extend `cmd/testgate` to emit coverage | Single suite run, no duplicate compute | Touches the strict-JSON instrument's contract; larger blast radius for a chore; couples two gates' failure modes |
| Gate the module total instead of domain | Simpler definition | 72.7% total mixes transports/entrypoints into the number the ticket cares about (domain logic); hides domain regressions behind well-tested infra |

## Decision

Chosen: **dedicated `line-coverage.yml` workflow + statement-weighted gate over `core/` + `engine/` at DOMAIN_THRESHOLD=78**, because it satisfies both ACs with the smallest blast radius: the number is published on every PR (AC-1), merging is blocked below the committed threshold (AC-2), and the 80% deviation is documented in the workflow header where the next person to touch the threshold will read it. A tripwire step (threshold 101 must exit 1, empty profile must exit 2) follows house precedent (coverage-matrix.yml, privacy-audit.yml) so the gate is proven to bite on every run.

## Consequences

- Every PR pays the full suite twice (test-gate + line-coverage). Accepted: the instruments stay independent; merging them is a future optimization if runner cost matters.
- `internal/`, `surfaces/`, `cmd/` coverage is reported (module total) but not gated. A regression there stays green.
- The threshold only moves by reviewed diff; lowering it requires a deviation note in the PR that does so.
- After merge, `line-coverage` must be added to the required status checks on `main` -- the check cannot be required before the workflow exists on the default branch.

## Addendum (2026-12-01, same day)

The first CI run measured the Linux domain number at 78.0% (25531/32737 = 77.988%). That is 31 covered statements fewer than the macOS baseline (78.1%) -- a platform delta in test behavior, not a code change. A 78 threshold therefore fails on CI by ~0.012pt (figure corrected per #233; the original addendum said 0.001pt, and PR #231's body and commit c825a286 carry the same wrong figure as historical records). `DOMAIN_THRESHOLD` is committed as 77: a whole-number ratchet below the CI floor, ~1pt of platform slack, still blocking regression and still targeting 80.

## Artifacts

- Ticket: https://github.com/samibel/graphi/issues/224
- Baseline evidence: this branch's PR body (commands + numbers)
- First CI failure (threshold 78 vs Linux 78.0%): run 46692199283
