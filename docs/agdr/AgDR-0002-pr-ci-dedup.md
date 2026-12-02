---
id: AgDR-0002
timestamp: 2026-12-02T10:00:00Z
agent: chief-of-staff
model: kimi-k2.7-code
session: 59c1d2b9-a96b-4e57-b3f1-ba1ecfe67723
trigger: user-prompt
status: executed
category: architecture
---

# PR CI dedup: scoped suite, relocated harness packages, deferred legs

> In the context of #236 (PR CI wall time ~27 min median against an owner target of ≤10), facing six full-suite executions per PR and a race run dominated by batch-harness packages, I decided to deduplicate by REMOVAL rather than artifact-sharing — scoping every per-PR suite run to a checked-in exclusion list, dropping three duplicate executions outright, and relocating the heavy harness packages to dedicated or nightly gates — accepting that harness package tests no longer gate pull requests directly, because the owner's directive (2026-12-02) is that the CLI does not need these long harness runs on every PR.

## Context

Measured on 2026-12-01 (three pushes, run-log createdAt→updatedAt): PR board wall time 27.4 / 17.8 / 27.3 min, median ≈27. The full Go suite ran SIX times per PR: `go test -race ./...` (27 min, the long pole), test-gate (~12), release-gate's internal testgate leg (~11-14), cgo-free-conformance's embedded suite (~10.7), release.yml's workspace test step (~10), line-coverage (~8-11.6). AgDR-0001 had accepted the test-gate + line-coverage duplication for instrument independence, noting "merging them is a future optimization if runner cost matters" — #236 is that moment.

Per-package timings (CI, 2026-12-01, suite/race seconds) showed the cost concentrated in batch harnesses, not product code: internal/release 254/796, internal/audit 191/768, engine/conformance 75/556, internal/bench 101/306, cmd/eval + internal/eval 40/379. The owner directive on the ticket: tests that are not necessary should be removed or rewritten; the CLI does not need complicated long-running tests.

A workflow-coverage map established where each candidate package would still execute per PR if scoped out of the suite: internal/eval (eval.yml, unfiltered), engine/conformance (executor-rollback.yml, unfiltered — the recorded premise of jvm-groundtruth.yml's nightly split), cmd/eval (hero tests, a recorded PR-gate invariant in eval-full.yml), internal/bench (bench.yml budget gate), internal/release + internal/audit (only tag-filtered or code-path executions). internal/jvmgroundtruth would have had ZERO remaining per-PR execution.

## Options Considered

| Option | Pros | Cons |
|--------|------|------|
| Artifact-sharing: one instrumented run, gates consume stream + coverage (ticket option 2) | Suite runs once; ~7 min board | Cross-workflow artifact plumbing with no SHA binding (none exists in the repo); revisits AgDR-0001's independence; largest diff |
| **Dedup by removal: scope all runs to an exclusion list, delete the three pure-duplicate executions (chosen)** | Instruments stay independent over an identical smaller scope; no artifact machinery; est. board ≈8 min; each change small and reviewable | Harness package tests stop gating PRs directly (mitigated: nightly + dedicated per-PR gates remain) |
| Shard the race run N=4 (ticket option 1) | 27 → ~8 min without touching test scope | Matrix complexity + join job; keeps paying for tests the owner calls unnecessary; deferred to a follow-up if the scoped run still exceeds 10 min |
| Move -race to main-push (ticket option 4) | PR board loses the 27-min pole entirely | Weakens a required gate's timing — the ticket allows it only as last resort with a recorded trade-off; not needed after scoping |

## Decision

Chosen: **dedup by removal**, in five parts:

1. **`.github/pr-suite-excludes.txt`** — single source of truth for the per-PR suite scope, with exact-or-child matching (a sibling sharing a string prefix, `internal/evalreport` vs `internal/eval`, is never excluded). Consumed by testgate's new `-exclude-file` flag (Go) and `scripts/pr-suite-packages.sh` (awk) — two implementations, one documented semantics. Entries: internal/release, internal/audit, internal/bench, internal/eval, cmd/eval, engine/conformance.
2. **Duplicate executions deleted**: release.yml's `go test ./...` step (compile check stays); cgo-free-conformance's embedded suite leg (new `-skip-tests` flag; every build-layer assertion unchanged); release-gate's testgate leg on `-context=pr` (a deferredRunner reports UNVERIFIED — never PASS — naming the standalone test-gate check as the measurement; policy stays in Go, the workflow still only states the context fact).
3. **Relocation, not deletion**: new `harness-nightly.yml` (05:00 UTC + dispatch) runs the full package tests AND the race leg for internal/release, internal/audit, internal/bench. eval.yml gains `go test ./cmd/eval/...` so the hero suite's recorded PR gate survives. internal/eval and engine/conformance needed no new home (unfiltered per-PR runs already exist).
4. **internal/jvmgroundtruth stays in the PR suite** — the only candidate whose removal would have left zero per-PR coverage; its fixture tests' speed is a follow-up review, not a silent drop.
5. **Shared heavy-scope filter** (`heavy-scope.yml`, reusable): inert docs-only PRs skip the heavy Go jobs. A file counts as inert only when NO Go file in the repo mentions its basename — suite tests and suite-run product code read checked-in docs directly (internal/importfanout's ratchet re-pins `docs/rc/ax16-import-fanout-ceiling.json`, internal/seamready resolves `docs/rc/seam-readiness.yaml` via declaration.go, provenance tests reference LICENSE), and a static exception list missed exactly those files in review (PR #237 round 1); asking the code directly cannot drift. All failure modes fail CLOSED: uncomputable diff → heavy, basename-check error → heavy, broken filter job → jobs run.

The 7 required check names are unchanged; no branch-protection edit is needed. Test CONTENT review (which harness tests are still necessary at all) is explicitly out of scope — follow-up tickets cover sharding fallback, content review, and the jvmgroundtruth decision.

## Consequences

- Estimated board wall time ≈8 min (race ~7-8 scoped is the pole; test-gate ~5-6; line-coverage ~5-6; cgo ~2; release-gate ~4-6). Verified on this PR's own run; if the race run still exceeds 10 min, the sharding fallback ticket activates.
- Harness package regressions (internal/release, internal/audit, internal/bench) no longer block the PR that causes them; they surface in harness-nightly (suite + race) or in the packages' remaining per-PR gates. Accepted per the owner directive; the nightly is treated like a main-line failure.
- release-gate on PRs permanently shows one UNVERIFIED leg. That is the honest reading: the measurement lives in the standalone test-gate check. Publish of a PASS scorecard stays refused on any UNVERIFIED in every context (AC-4 machinery unchanged).
- The two exclusion implementations (Go, awk) must evolve together; both files say so in their headers.
- Skipped-via-filter required checks rely on GitHub treating job-level `if:` skips as non-blocking; verified empirically with a docs-only PR after merge (recorded in the #236 PR body), with the revert path being the removal of the `if:` lines.

## Artifacts

- Ticket: https://github.com/samibel/graphi/issues/236
- Baseline measurements: #236 PR body (run IDs 46707445980, 46705284xxx, 46697741xxx)
- Amends: AgDR-0001 (the "duplicate full-suite run per PR" consequence now reads: two SCOPED runs over an identical smaller package set)
- Follow-ups: race-sharding fallback, harness test-content review, jvmgroundtruth fixture-test review
