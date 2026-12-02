package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/samibel/graphi/internal/bench"
	"github.com/samibel/graphi/internal/evalreport"
)

// DefaultGates returns the hard constituent gates: each must succeed for a
// release, but none contributes a score — the 9/10 verdict comes from the
// measured eval scorecard report (DefaultEvalReport) and the measured web
// suite (DefaultUX).
func DefaultGates() map[string]Runner {
	return map[string]Runner{
		// testgate is read STRUCTURALLY, not by exit code alone: since SW-250
		// the suite has four answers and the exit code is only the label on
		// one of them. See testgate_runner.go for the transport decision.
		"testgate": &testgateRunner{
			timeout: 16 * time.Minute,
			score:   100,
		},
		"coverage": &shellRunner{
			name:    "coverage",
			cmd:     "go",
			args:    []string{"run", "./cmd/coverage", "-check"},
			timeout: 5 * time.Minute,
			score:   100,
		},
		"privacy": &privacyRunner{
			timeout: 5 * time.Minute,
			score:   100,
		},
		"bench-budget": &invariantBenchRunner{
			budgetPath: "bench/bench-budget.yml",
			timeout:    10 * time.Minute,
			score:      100,
			run:        bench.RunEnvironmentIndependent,
		},
	}
}

// testgateDeferredDetail is the UNVERIFIED detail a pull-request run reports
// for the testgate leg (GH-236). It names the substitute measurement and the
// place the leg still runs unmodified, so the banner never reads as "the
// suite was green here".
const testgateDeferredDetail = "deferred on the pr context (GH-236): the standalone test-gate check runs the strict all-green suite on this PR; " +
	"main and the release path run it inside release-gate (release-dag re-runs release-gate on the pushed SHA)"

// deferredRunner stands in for a gate whose execution is owned by another
// check in this context. It reports UNVERIFIED — never PASS — so the verdict
// banner, the step summary and the publish guard all keep telling the truth:
// this run did not take the measurement. UNVERIFIED is non-blocking on the pr
// context and blocking on release, which is exactly the policy for a
// measurement this run deliberately did not take (policy.go).
type deferredRunner struct{ detail string }

func (r *deferredRunner) Run() (float64, error) {
	return 0, &UnverifiedError{Detail: r.detail}
}

// gatesForContext applies the context-owned gate substitutions. On the pr
// context the testgate leg is deferred to the standalone test-gate check
// (GH-236) — the suite ran there on the same checkout, so executing it again
// inside release-gate measured nothing new and cost the PR board its longest
// duplicate. The key stays in the map: a required gate that vanishes is ERROR
// (policy.go), and this leg DID report — as UNVERIFIED. On every other
// context the real runner is kept. The workflow states the context fact; what
// the fact means is decided here, beside the gates.
func gatesForContext(ctx Context) map[string]Runner {
	gates := DefaultGates()
	if ctx == ContextPR {
		gates["testgate"] = &deferredRunner{detail: testgateDeferredDetail}
	}
	return gates
}

// DefaultEvalReport runs the Tier-1 eval scorecard (measured area scores,
// signal/perf/setup metrics, regressions vs baseline) and parses the report.
func DefaultEvalReport() (evalreport.Report, error) {
	dir, err := os.MkdirTemp("", "graphi-release-gate-eval-*")
	if err != nil {
		return evalreport.Report{}, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "report.json")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "run", "./cmd/eval",
		"-manifest", "corpus/manifest.json", "-tier", "1", "-out", out)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// A Tier-1 regression exits non-zero but still writes the report; the gate
	// blocks on the report's regression list, so only a MISSING report is fatal.
	runErr := cmd.Run()
	raw, err := os.ReadFile(out)
	if err != nil {
		if runErr != nil {
			return evalreport.Report{}, fmt.Errorf("eval run: %v: %s", runErr, strings.TrimSpace(stderr.String()))
		}
		return evalreport.Report{}, fmt.Errorf("read eval report: %w", err)
	}
	var report evalreport.Report
	if err := json.Unmarshal(raw, &report); err != nil {
		return evalreport.Report{}, fmt.Errorf("parse eval report: %w", err)
	}
	return report, nil
}

// requiredUXSuites are the UX scenarios the PRD names, mapped to their web
// test suites: symbol search, why-connected (edge + two-node compare),
// agent-context export, and the agent-tool panel incl. confidence/evidence
// and unavailable/partial states.
var requiredUXSuites = []string{
	"SymbolSearchPanel.test.tsx",
	"WhyConnectedPanel.test.tsx",
	"CompareConnectionPanel.test.tsx",
	"ExportAgentContext.test.tsx",
	"AgentToolsPanel.test.tsx",
}

// DefaultUX runs the web test suite with the JSON reporter and derives the
// measured ux score: pass fraction × required-suite presence fraction.
func DefaultUX() (evalreport.UXMetrics, error) {
	dir, err := os.MkdirTemp("", "graphi-release-gate-ux-*")
	if err != nil {
		return evalreport.UXMetrics{}, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "vitest.json")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "npx", "vitest", "run", "--reporter=json", "--outputFile="+out)
	cmd.Dir = filepath.Join(".", "web")
	cmd.Env = append(os.Environ(), "CI=true", "NO_UPDATE_NOTIFIER=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// A failing suite still writes the JSON report; the pass fraction carries
	// the failure into the score, so only a missing report is fatal.
	runErr := cmd.Run()
	raw, err := os.ReadFile(out)
	if err != nil {
		if runErr != nil {
			return evalreport.UXMetrics{}, fmt.Errorf("web tests: %v: %s", runErr, strings.TrimSpace(stderr.String()))
		}
		return evalreport.UXMetrics{}, fmt.Errorf("read vitest report: %w", err)
	}
	var parsed struct {
		NumTotalTests  int `json:"numTotalTests"`
		NumPassedTests int `json:"numPassedTests"`
		TestResults    []struct {
			Name string `json:"name"`
		} `json:"testResults"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return evalreport.UXMetrics{}, fmt.Errorf("parse vitest report: %w", err)
	}
	files := make([]string, 0, len(parsed.TestResults))
	for _, tr := range parsed.TestResults {
		files = append(files, tr.Name)
	}
	return DeriveUX(parsed.NumTotalTests, parsed.NumPassedTests, files), nil
}

// DeriveUX computes the ux metrics from suite counts and the executed test
// files. Score = pass fraction × required-suite presence fraction × 100.
func DeriveUX(total, passed int, files []string) evalreport.UXMetrics {
	m := evalreport.UXMetrics{TotalTests: total, PassedTests: passed}
	for _, want := range requiredUXSuites {
		found := false
		for _, f := range files {
			if strings.HasSuffix(f, want) {
				found = true
				break
			}
		}
		if found {
			m.RequiredFound = append(m.RequiredFound, want)
		} else {
			m.RequiredMissing = append(m.RequiredMissing, want)
		}
	}
	sort.Strings(m.RequiredFound)
	sort.Strings(m.RequiredMissing)
	if total > 0 {
		passFraction := float64(passed) / float64(total)
		presence := float64(len(m.RequiredFound)) / float64(len(requiredUXSuites))
		m.Score = passFraction * presence * 100
	}
	return m
}

type shellRunner struct {
	name    string
	cmd     string
	args    []string
	env     []string
	timeout time.Duration
	score   float64
}

type invariantBenchRunner struct {
	budgetPath string
	timeout    time.Duration
	score      float64
	run        func(context.Context, bench.HarnessConfig) (bench.Metrics, error)
}

func (r *invariantBenchRunner) Run() (float64, error) {
	manifest, err := bench.LoadManifest(r.budgetPath)
	if err != nil {
		return 0, fmt.Errorf("bench-budget: load manifest: %w", err)
	}
	projected, err := bench.EnvironmentIndependentManifest(manifest)
	if err != nil {
		return 0, fmt.Errorf("bench-budget: project manifest: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	metrics, err := r.run(ctx, bench.HarnessConfig{})
	if err != nil {
		return 0, fmt.Errorf("bench-budget: measure environment-independent metrics: %w", err)
	}
	if manifest.FixtureDigest != "" && manifest.FixtureDigest != metrics.FixtureDigest {
		return 0, fmt.Errorf("bench-budget: fixture digest mismatch — measured %s != pinned %s",
			metrics.FixtureDigest, manifest.FixtureDigest)
	}
	report := bench.Gate(metrics.EnvironmentIndependentMap(), projected)
	if !report.Pass {
		return 0, fmt.Errorf("bench-budget: %s", strings.TrimSpace(report.FormatFailure()))
	}
	return r.score, nil
}

func (r *shellRunner) Run() (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.cmd, r.args...)
	cmd.Env = r.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(strings.Join(nonEmptyStrings(stdout.String(), stderr.String()), "\n"))
		if detail == "" {
			return 0, fmt.Errorf("%s: %w", r.name, err)
		}
		return 0, fmt.Errorf("%s: %w: %s", r.name, err, detail)
	}
	return r.score, nil
}

func nonEmptyStrings(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// privacyRunner runs `graphi privacy-audit` with the elevation the audit's
// zero-outbound check needs: creating the loopback-only network namespace
// requires CAP_SYS_ADMIN, and without it the audit reports UNVERIFIED, which
// by design exits non-zero (false-green prevention). It mirrors the dedicated
// privacy-audit workflow: build the binary once, then execute it — under
// passwordless sudo when the process is not already root (the GitHub runner
// case). `go run` under sudo would resolve the toolchain as root, so the
// build/execute split is deliberate.
type privacyRunner struct {
	timeout time.Duration
	score   float64
}

func (r *privacyRunner) Run() (float64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()

	dir, err := os.MkdirTemp("", "graphi-release-gate-*")
	if err != nil {
		return 0, fmt.Errorf("privacy: temp dir: %w", err)
	}
	defer os.RemoveAll(dir)
	bin := filepath.Join(dir, "graphi")

	build := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/graphi")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	var buildErr bytes.Buffer
	build.Stderr = &buildErr
	if err := build.Run(); err != nil {
		return 0, fmt.Errorf("privacy: build graphi: %w: %s", err, strings.TrimSpace(buildErr.String()))
	}

	argv := []string{bin, "privacy-audit"}
	if os.Geteuid() != 0 && sudoAvailable(ctx) {
		argv = append([]string{"sudo", "-n"}, argv...)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Never a false green: the AUDIT keeps its non-zero exit on
		// UNVERIFIED, and this runner only classifies — it distinguishes
		// "cannot observe the network layer on this platform" (macOS /
		// unprivileged local runs — no loopback-only netns) from an actual
		// violation, and says so as *UnverifiedError.
		//
		// What that costs is policy.go's decision, and since SW-251 it is no
		// longer free. The claim below — that the Linux CI deny-egress gate
		// verifies the invariant for real — is a documented ASSUMPTION, not
		// SHA-bound evidence for this commit, so it buys a pull request and
		// nothing more: on `main` and the release path an unobservable
		// zero-outbound posture blocks. Substitute evidence that would earn
		// more is a filed infrastructure story, not this text.
		combined := out.String() + stderr.String()
		if strings.Contains(combined, "UNVERIFIED") && !strings.Contains(combined, "VIOLATED") {
			return r.score, &UnverifiedError{Detail: "privacy zero-outbound unverified on this platform (no netns isolation); verified by the Linux CI deny-egress gate"}
		}
		return 0, fmt.Errorf("privacy: %w: %s%s", err, strings.TrimSpace(out.String()), strings.TrimSpace(stderr.String()))
	}
	return r.score, nil
}

// UnverifiedError marks a gate that could not be OBSERVED (as opposed to
// failing) — the absence of a measurement, not a bad one. It is one of the two
// typed errors that reach the four-state classification; GateError in policy.go
// is the other. Whether it blocks depends on the execution context and is
// decided there, never here.
type UnverifiedError struct{ Detail string }

func (e *UnverifiedError) Error() string { return e.Detail }

// sudoAvailable probes for passwordless sudo (the GitHub-runner case) without
// ever prompting.
func sudoAvailable(ctx context.Context) bool {
	return exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil
}
