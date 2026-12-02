// Command testgate runs the default test suite under CGO_ENABLED=0 and requires
// a complete all-green result. No expected test failure is accepted: named
// tests, package/setup failures, build failures, producer stderr, and producer
// status inconsistencies all fail closed.
//
// Usage:
//
//	go run ./cmd/testgate
//	go run ./cmd/testgate -json
//	go run ./cmd/testgate -target ./internal/example
//	go run ./cmd/testgate -exclude-file ci/pr-suite-excludes.txt
//	go run ./cmd/testgate -stdin -producer-exit-code 0 < go-test-events.json
//
// Direct mode is recommended because testgate captures stdout, stderr, and the
// go test exit status itself. Stdin mode requires the producer's recorded exit
// code explicitly; a plain shell pipeline cannot safely communicate it.
//
// -exclude-file names a file with one first-party package path per line ('#'
// comments and blank lines ignored). During ./... discovery a listed package
// and every package below it are left out of the run (GH-236: heavy harness
// packages that keep their own dedicated or nightly gates no longer ride the
// per-PR suite). The flag is valid only with ./... discovery — combining it
// with -stdin or an explicit -target is rejected, because an exclusion that
// silently does not apply is worse than none.
//
// Exit codes are the four verdicts, not a boolean (SW-250):
//
//	0  GREEN       — a complete stream with no failures and nothing unverified
//	1  NOT GREEN   — at least one test, package, build or producer failure
//	2  ERROR       — the gate could not obtain or validate the run, or the
//	                 UNVERIFIED channel carried something it will not interpret
//	3  UNVERIFIED  — no failure, but a gate reported it could not measure
//
// With -json the machine-readable verdict goes to stdout and the human prose
// to stderr, so a caller can read the structured result without parsing prose
// while an operator still sees the same words in the log. Without -json the
// prose goes to stdout, unchanged.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/samibel/graphi/internal/testgate"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("testgate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	readStdin := fs.Bool("stdin", false, "read a go test -json stream from stdin instead of running go test")
	target := fs.String("target", "./...", "test target when running go test")
	excludeFile := fs.String("exclude-file", "", "file of package paths excluded from ./... discovery (one per line, '#' comments; GH-236)")
	timeout := fs.Duration("timeout", 15*time.Minute, "overall timeout when running go test")
	producerExitCode := fs.Int("producer-exit-code", -1, "recorded producer exit code (required with -stdin)")
	emitJSON := fs.Bool("json", false, "write the machine-readable verdict to stdout and the human prose to stderr")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "testgate: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "testgate: timeout must be greater than zero")
		return 2
	}
	if *excludeFile != "" && (*readStdin || *target != "./...") {
		fmt.Fprintln(stderr, "testgate: -exclude-file applies to ./... discovery only; it cannot be combined with -stdin or an explicit -target")
		return 2
	}

	var excludes []string
	if *excludeFile != "" {
		var err error
		excludes, err = readExcludes(*excludeFile)
		if err != nil {
			fmt.Fprintf(stderr, "testgate: %v\n", err)
			return 2
		}
	}

	var stream []byte
	status := testgate.ProducerStatus{}
	if *readStdin {
		if *producerExitCode < 0 {
			fmt.Fprintln(stderr, "testgate: -stdin requires -producer-exit-code; a JSON pipe alone loses the producer status")
			return 2
		}
		buf, err := io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintf(stderr, "testgate: read stdin: %v\n", err)
			return 2
		}
		stream = buf
		status.ExitCode = *producerExitCode
	} else {
		if *producerExitCode >= 0 {
			fmt.Fprintln(stderr, "testgate: -producer-exit-code is only valid with -stdin")
			return 2
		}
		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		defer cancel()

		env := append(os.Environ(), "CGO_ENABLED=0")
		targets := []string{*target}
		if *target == "./..." {
			var err error
			targets, err = discoverFirstPartyTargets(ctx, env, excludes)
			if err != nil {
				fmt.Fprintf(stderr, "testgate: discover first-party packages: %v\n", err)
				return 2
			}
		}
		cmdArgs := append([]string{"test", "-json"}, targets...)
		cmd := exec.CommandContext(ctx, "go", cmdArgs...)
		cmd.Env = env
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		err := cmd.Run()
		stream = outBuf.Bytes()
		status.Stderr = errBuf.String()
		if err == nil {
			status.ExitCode = 0
		} else {
			var exitErr *exec.ExitError
			switch {
			case ctx.Err() != nil:
				fmt.Fprintf(stderr, "testgate: go test did not complete: %v\n", ctx.Err())
				if status.Stderr != "" {
					fmt.Fprintf(stderr, "testgate: go test stderr: %s\n", status.Stderr)
				}
				return 2
			case errors.As(err, &exitErr) && exitErr.ExitCode() >= 0:
				status.ExitCode = exitErr.ExitCode()
			case errors.As(err, &exitErr):
				fmt.Fprintf(stderr, "testgate: go test terminated without an exit code: %v\n", err)
				return 2
			default:
				fmt.Fprintf(stderr, "testgate: start go test: %v\n", err)
				return 2
			}
		}
	}

	res, err := testgate.EvaluateWithProducer(bytes.NewReader(stream), status)
	if err != nil {
		fmt.Fprintf(stderr, "testgate: evaluate: %v\n", err)
		return 2
	}
	// SW-250's transport decision. EvaluateResult has carried a machine-readable
	// summary since SW-249, but nothing could get it out of this binary: main
	// printed prose and cmd/release-gate read the exit code alone. Recognising a
	// marker is worthless if the result cannot cross a process boundary, so the
	// struct itself is now an output.
	if *emitJSON {
		encoded, err := json.Marshal(res)
		if err != nil {
			fmt.Fprintf(stderr, "testgate: encode verdict: %v\n", err)
			return 2
		}
		fmt.Fprintf(stdout, "%s\n", encoded)
		fmt.Fprint(stderr, testgate.FormatVerdict(res))
	} else {
		fmt.Fprint(stdout, testgate.FormatVerdict(res))
	}
	return testgate.ExitCode(res)
}

// discoverFirstPartyTargets preserves ./... auto-discovery while preventing a
// preceding npm install from turning vendored Go snippets/tests inside
// node_modules into executable CI code. go list only inspects package metadata;
// the returned explicit import paths are what go test is allowed to execute.
// Packages matching the excludes list (exact path or any package below it) are
// dropped from the discovered set (GH-236).
func discoverFirstPartyTargets(ctx context.Context, env []string, excludes []string) ([]string, error) {
	return discoverFirstPartyTargetsWithRunner(ctx, env, runGoList, excludes)
}

type goListRunner func(context.Context, []string) (stdout, stderr []byte, err error)

func runGoList(ctx context.Context, env []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "./...")
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func discoverFirstPartyTargetsWithRunner(ctx context.Context, env []string, runner goListRunner, excludes []string) ([]string, error) {
	out, stderr, err := runner(ctx, env)
	if err != nil {
		detail := strings.TrimSpace(string(stderr))
		if detail != "" {
			return nil, fmt.Errorf("go list ./...: %w: %s", err, detail)
		}
		return nil, fmt.Errorf("go list ./...: %w", err)
	}
	// A successful go command may emit module-download diagnostics on stderr.
	// They are not package paths and must never enter the strict test target set.
	return filterFirstPartyTargets(strings.Fields(string(out)), excludes)
}

// readExcludes parses an -exclude-file: one package path per line, '#' comment
// lines and blank lines ignored. An unreadable file is an error, never an
// empty exclusion set — a gate that cannot read its own scope must not guess.
func readExcludes(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read exclude file %s: %w", path, err)
	}
	var excludes []string
	for n, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.ContainsAny(line, " \t") {
			return nil, fmt.Errorf("exclude file %s line %d: %q is not a single package path", path, n+1, line)
		}
		excludes = append(excludes, line)
	}
	return excludes, nil
}

// excluded reports whether target is named by an exclusion — either exactly or
// as a package below a named one. Exact-or-child matching keeps a listed path
// from swallowing a sibling that merely shares its string prefix.
func excluded(target string, excludes []string) bool {
	for _, ex := range excludes {
		if target == ex || strings.HasPrefix(target, ex+"/") {
			return true
		}
	}
	return false
}

func filterFirstPartyTargets(targets []string, excludes []string) ([]string, error) {
	filtered := make([]string, 0, len(targets))
	for _, target := range targets {
		dependencyTree := false
		for _, segment := range strings.Split(target, "/") {
			if segment == "node_modules" {
				dependencyTree = true
				break
			}
		}
		if !dependencyTree && !excluded(target, excludes) {
			filtered = append(filtered, target)
		}
	}
	if len(filtered) == 0 {
		return nil, fmt.Errorf("go list returned no first-party packages")
	}
	return filtered, nil
}
