#!/bin/bash
# bench.sh — Run HTTP benchmarks against an EdgeFlow instance.
#
# Prerequisites:
#   go install github.com/rakyll/hey@latest
#   OR: brew install hey
#
# Usage:
#   ./scripts/bench.sh [target_url] [requests] [concurrency]
#
# Examples:
#   ./scripts/bench.sh                                    # defaults
#   ./scripts/bench.sh http://localhost:8080/ 5000 50

set -euo pipefail

TARGET="${1:-http://localhost:8080/}"
REQUESTS="${2:-1000}"
CONCURRENCY="${3:-20}"

# ── Checks ───────────────────────────────────────────────────────────────────
if ! command -v hey &>/dev/null; then
  echo "Error: 'hey' is not installed."
  echo "Install with: go install github.com/rakyll/hey@latest"
  echo "        or:   brew install hey"
  exit 1
fi

echo "============================================="
echo " EdgeFlow Benchmark"
echo "============================================="
echo " Target:       ${TARGET}"
echo " Requests:     ${REQUESTS}"
echo " Concurrency:  ${CONCURRENCY}"
echo "============================================="
echo ""

# ── Warmup ───────────────────────────────────────────────────────────────────
echo "▸ Warmup (100 requests, 10 concurrent) ..."
hey -n 100 -c 10 -q 200 "${TARGET}" > /dev/null 2>&1
echo "  Done."
echo ""

# ── Main benchmark ───────────────────────────────────────────────────────────
echo "▸ Running benchmark ..."
echo ""
hey -n "${REQUESTS}" -c "${CONCURRENCY}" "${TARGET}"

echo ""
echo "============================================="
echo " Benchmark complete."
echo "============================================="
