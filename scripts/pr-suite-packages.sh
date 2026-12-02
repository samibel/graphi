#!/usr/bin/env bash
# GH-236 — print the first-party package list for the per-PR suite runs
# (line-coverage, go test -race), minus the harness packages listed in
# .github/pr-suite-excludes.txt.
#
# The matching semantics mirror cmd/testgate's excluded(): a package is
# dropped when it equals a listed path or sits below it; a sibling sharing
# only a string prefix (internal/evalreport vs internal/eval) is NEVER
# dropped. Change both implementations together.
set -euo pipefail
cd "$(dirname "$0")/.."

go list ./... | grep -v node_modules | awk '
  NR==FNR { if ($1 != "" && $1 !~ /^#/) ex[$1]=1; next }
  {
    skip=0
    for (e in ex) if ($1 == e || index($1, e "/") == 1) { skip=1; break }
    if (!skip) print
  }
' .github/pr-suite-excludes.txt -
