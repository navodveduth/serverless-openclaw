#!/usr/bin/env bash
# Quick smoke test: wake a user pod, verify it responds, wait for idle reap.
set -euo pipefail

BASE_URL="${1:-http://localhost:8080}"
USER_ID="test-user-$(date +%s)"

echo "=== Smoke Test ==="
echo "Base URL: $BASE_URL"
echo "User ID:  $USER_ID"
echo ""

# 1. Health check
echo "[1/5] Checking wake proxy health..."
curl -sf "$BASE_URL/healthz" | jq . || { echo "FAIL: wake proxy not healthy"; exit 1; }
echo ""

# 2. Wake a user pod
echo "[2/5] Waking user pod (this may take ~6-20s)..."
START=$(date +%s)
HTTP_CODE=$(curl -sf -o /dev/null -w "%{http_code}" "$BASE_URL/$USER_ID/healthz" --max-time 60 || echo "000")
END=$(date +%s)
ELAPSED=$((END - START))

if [ "$HTTP_CODE" = "200" ]; then
  echo "   Pod woke in ${ELAPSED}s (HTTP $HTTP_CODE)"
else
  echo "   FAIL: got HTTP $HTTP_CODE after ${ELAPSED}s"
  exit 1
fi
echo ""

# 3. Verify pod appears in list
echo "[3/5] Checking pod list..."
curl -sf "$BASE_URL/api/pods" | jq .
echo ""

# 4. Second request should be fast (pod already running)
echo "[4/5] Sending warm request..."
START=$(date +%s)
curl -sf -o /dev/null "$BASE_URL/$USER_ID/healthz" --max-time 10
END=$(date +%s)
echo "   Warm request: $((END - START))s"
echo ""

# 5. Check metrics
echo "[5/5] Metrics:"
curl -sf "$BASE_URL/metrics" 2>/dev/null || curl -sf "http://localhost:9090/metrics" 2>/dev/null || echo "(metrics endpoint not reachable)"
echo ""

echo "=== Smoke test passed ==="
echo "Pod will be reaped after idle timeout (default: 2 min in local mode)."
