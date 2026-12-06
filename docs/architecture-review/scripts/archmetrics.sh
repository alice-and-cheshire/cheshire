#!/usr/bin/env bash
# archmetrics.sh — reproduce the architecture metrics of docs/architecture-review and compare them
# with the committed baseline (docs/architecture-review/raw/metrics.json).
#
#   docs/architecture-review/scripts/archmetrics.sh            # all metrics into $OUT, delta.md, gate
#   OUT=$PWD/docs/architecture-review/raw BASELINE= GATE= …     # refresh the committed baseline
#   SKIP_TESTS=1 …                                              # reuse $OUT/cover.txt (or no coverage)
#   SKIP_AST_METRICS=1 …                                        # skip ast-metrics (MI) — the slowest tool
#
# Needs Go and network access once (go install of pinned tool versions into $TOOLS); the analysis
# itself is offline. Exit code 1 when the gate (scripts/archscan/gate.json) fails, so CI runs it
# as is: `make archmetrics` (.github/workflows/architecture.yml, with SKIP_AST_METRICS=1).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../../.." && pwd)
HERE="$ROOT/docs/architecture-review"
OUT=${OUT:-"${TMPDIR:-/tmp}/cheshire-archmetrics"}
TOOLS=${TOOLS:-"${TMPDIR:-/tmp}/cheshire-archtools"}
BASELINE=${BASELINE-"$HERE/raw/metrics.json"}
GATE=${GATE-"$HERE/scripts/archscan/gate.json"}

SPM_GO=github.com/fdaines/spm-go@v0.11.1
GOCYCLO=github.com/fzipp/gocyclo/cmd/gocyclo@v0.6.0
GOCOGNIT=github.com/uudashr/gocognit/cmd/gocognit@v1.3.0
DUPL=github.com/mibk/dupl@v1.1.0
AST_METRICS=github.com/ast-metrics/ast-metrics/cmd/ast-metrics@v0.44.0
GOLANGCI=github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0

mkdir -p "$OUT" "$TOOLS/bin"
export GOBIN="$TOOLS/bin"
tool() { # $1 = binary name, $2 = module@version
	[ -x "$GOBIN/$1" ] || (cd "$TOOLS" && GOFLAGS=-mod=mod go install "$2")
}
tool spm-go "$SPM_GO"
tool gocyclo "$GOCYCLO"
tool gocognit "$GOCOGNIT"
tool dupl "$DUPL"
tool golangci-lint "$GOLANGCI"
[ -n "${SKIP_AST_METRICS:-}" ] || tool ast-metrics "$AST_METRICS"

cd "$ROOT"
echo "== package metrics (spm-go)" >&2
# spm-go prints progress lines around its JSON. Its Ca is wrong in v0.11.1 (cmd/all.go appends
# the dependency to the wrong key), so archscan's Ca/Ce/I/D are the ones to read; spm-go stays
# for its HTML and as a cross-check of Ce.
"$GOBIN/spm-go" all -f json | sed -n '/^{/,/^}/p' >"$OUT/spm-go.json"
"$GOBIN/spm-go" all >"$OUT/spm-go.txt"
"$GOBIN/spm-go" all --html >/dev/null && mv spm-go/output.html "$OUT/spm-go.html" && rmdir spm-go

echo "== complexity (gocyclo, gocognit)" >&2
"$GOBIN/gocyclo" -over 0 cmd internal | sort -rn >"$OUT/gocyclo.txt"
"$GOBIN/gocognit" -over 0 cmd internal 2>/dev/null | sort -rn >"$OUT/gocognit.txt"

echo "== duplication (dupl, production code)" >&2
find cmd internal -name '*.go' ! -name '*_test.go' | sort >"$OUT/prodfiles.txt"
"$GOBIN/dupl" -t 80 -plumbing -files <"$OUT/prodfiles.txt" >"$OUT/dupl-t80.txt" || true
"$GOBIN/dupl" -t 50 -plumbing -files <"$OUT/prodfiles.txt" >"$OUT/dupl-t50.txt" || true
rm "$OUT/prodfiles.txt"

echo "== layer rules (golangci-lint depguard, .golangci.yml)" >&2
# The same rules as `make lint` (no exclusions since plan step 4); archscan counts every
# violation by rules.json for the gate.
"$GOBIN/golangci-lint" run --config "$ROOT/.golangci.yml" --max-issues-per-linter 0 --max-same-issues 0 ./... \
	>"$OUT/depguard.txt" 2>&1 || true

if [ -z "${SKIP_AST_METRICS:-}" ]; then
	echo "== maintainability index (ast-metrics, production code only)" >&2
	src=$(mktemp -d)
	rsync -a --include='*/' --exclude='*_test.go' --include='*.go' --exclude='*' cmd internal "$src/"
	(cd "$TOOLS" && "$GOBIN/ast-metrics" analyze --report-json "$OUT/ast-metrics.json" "$src" \
		>"$OUT/ast-metrics.txt" 2>&1) || true
	# paths of the temporary copy and of this checkout do not belong in a committed report
	sed -i.bak "s#$src/##g; s#$ROOT/##g" "$OUT/ast-metrics.json" "$OUT/ast-metrics.txt" && rm -f "$OUT"/ast-metrics.*.bak
	rm -rf "$src"
fi

if [ -z "${SKIP_TESTS:-}" ]; then
	echo "== coverage (go test -cover)" >&2
	go test -cover ./cmd/... ./internal/... >"$OUT/cover.txt" 2>&1 || {
		echo "tests failed, see $OUT/cover.txt" >&2
		exit 1
	}
fi

echo "== churn (commits per package, last 365 days)" >&2
git log --since=365.days --format='@%H' --name-only -- '*.go' |
	awk '/^@/{c=$0; next} NF && $0 !~ /_test\.go$/ {d=$0; sub(/\/[^\/]+$/,"",d); k=c" "d; if(!(k in s)){s[k]=1; n[d]++}} END{for(d in n) print n[d], d}' |
	sort -rn >"$OUT/churn.txt"

echo "== archscan (graph, interfaces, cohesion, gate)" >&2
args=(-root "$ROOT" -out "$OUT" -rules "$HERE/scripts/archscan/rules.json"
	-gocognit "$OUT/gocognit.txt" -gocyclo "$OUT/gocyclo.txt" -churn "$OUT/churn.txt" -dupl "$OUT/dupl-t80.txt")
[ -f "$OUT/cover.txt" ] && args+=(-cover "$OUT/cover.txt")
[ -f "$OUT/ast-metrics.json" ] && args+=(-astm "$OUT/ast-metrics.json")
[ -n "$BASELINE" ] && [ "$BASELINE" != "$OUT/metrics.json" ] && [ -f "$BASELINE" ] && args+=(-baseline "$BASELINE")
[ -n "$GATE" ] && args+=(-gate "$GATE")
(cd "$HERE/scripts/archscan" && go run . "${args[@]}")

echo "Reports in $OUT: packages.md, graph.md, interfaces.md, structs.md, dsm.csv, hub-graph.dot, delta.md" >&2
