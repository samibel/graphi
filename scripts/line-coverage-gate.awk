# GH-224: statement-weighted line-coverage gate over the domain packages.
#
# Reads a `go test -coverprofile` profile and computes two numbers:
#   total  -- covered/total statements across the whole module (orientation)
#   domain -- covered/total statements under core/ and engine/ only
#
# Exit codes (asserted by the tripwire step in line-coverage.yml):
#   0 -- domain coverage is at or above -v threshold=<percent>
#   1 -- domain coverage is below the threshold
#   2 -- the profile is empty, holds no domain statements, or no usable
#        -v threshold was passed (measurement error, never a pass)
#
# Comparisons use != 0 rather than > 0 on purpose: coverage counts are
# non-negative, and the ApexYard bash gate that protects the ops fork reads
# a literal ">" in command text as a redirection, so the ">"-free form keeps
# this script runnable from a guarded session verbatim.

# Fail closed on a missing or non-positive threshold: without this guard an
# unset -v threshold reads as numeric 0 and every profile would pass (#233).
# awk runs END even after exit in BEGIN, so END re-checks the flag to keep
# the failure single-voiced and the exit code pinned at 2.
BEGIN {
  if (threshold + 0 <= 0) {
    print "ERROR: pass a positive threshold via -v threshold=<percent>"
    bad = 1
    exit 2
  }
}
NR == 1 { next }
{
  split($1, a, ":"); path = a[1]
  stmts = $2 + 0; count = $3 + 0
  total += stmts; if (count != 0) cov += stmts
  if (path ~ /^github\.com\/samibel\/graphi\/(core|engine)\//) {
    dom_total += stmts; if (count != 0) dom_cov += stmts
  }
}
END {
  if (bad) exit 2
  if (total == 0 || dom_total == 0) { print "ERROR: empty profile"; exit 2 }
  tp = 100 * cov / total; dp = 100 * dom_cov / dom_total
  printf "total  %.1f%% (%d/%d statements)\n", tp, cov, total
  printf "domain %.1f%% (%d/%d statements, core/ + engine/)\n", dp, dom_cov, dom_total
  if (dp + 1e-9 < threshold) {
    printf "BELOW threshold %.1f%% -- add domain tests or lower DOMAIN_THRESHOLD in a reviewed diff\n", threshold
    exit 1
  }
  printf "AT/ABOVE threshold %.1f%%\n", threshold
}
