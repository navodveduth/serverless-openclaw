#!/usr/bin/env bash
# One-command local bring-up for openclaw-serverless on kind.
# Usage: ./scripts/local-up.sh
#
# Prerequisites: docker, kind, kubectl, kustomize (or kubectl with kustomize support)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(dirname "$SCRIPT_DIR")"
CLUSTER_NAME="openclaw-serverless"
NAMESPACE="openclaw-serverless"

echo "=== OpenClaw Serverless - Local Bring-Up ==="
echo ""

# --- Check prerequisites ---
for cmd in docker kind kubectl; do
  if ! command -v "$cmd" &>/dev/null; then
    echo "ERROR: '$cmd' is required but not found. Install it first."
    exit 1
  fi
done

# --- Create kind cluster if it doesn't exist ---
if kind get clusters 2>/dev/null | grep -q "^${CLUSTER_NAME}$"; then
  echo "[1/6] Kind cluster '${CLUSTER_NAME}' already exists, reusing."
else
  echo "[1/6] Creating kind cluster '${CLUSTER_NAME}'..."
  cat <<EOF | kind create cluster --name "$CLUSTER_NAME" --config=-
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: 30080
        hostPort: 8080
        protocol: TCP
EOF
fi

kubectl cluster-info --context "kind-${CLUSTER_NAME}" >/dev/null 2>&1
echo "   Cluster ready."

# --- Build images ---
echo "[2/6] Building wake-proxy image..."
docker build -t openclaw-serverless/wake-proxy:latest "$PROJECT_DIR/wake-proxy"

echo "[3/6] Building OpenClaw serverless image..."
docker build -t openclaw-serverless/openclaw:latest -f "$PROJECT_DIR/docker/Dockerfile.openclaw" "$PROJECT_DIR/docker"

# --- Load images into kind ---
echo "[4/6] Loading images into kind cluster..."
kind load docker-image openclaw-serverless/wake-proxy:latest --name "$CLUSTER_NAME"
kind load docker-image openclaw-serverless/openclaw:latest --name "$CLUSTER_NAME"

# --- Deploy with kustomize ---
echo "[5/6] Deploying to cluster..."
kubectl apply -k "$PROJECT_DIR/k8s/overlays/local"

# Wait for wake-proxy to be ready
echo "   Waiting for wake-proxy deployment..."
kubectl -n "$NAMESPACE" rollout status deployment/wake-proxy --timeout=120s

# --- Expose via NodePort for local access ---
kubectl -n "$NAMESPACE" patch svc wake-proxy --type='json' \
  -p='[{"op":"replace","path":"/spec/type","value":"NodePort"},{"op":"replace","path":"/spec/ports/0/nodePort","value":30080}]' \
  2>/dev/null || true

echo ""
echo "[6/6] Done! OpenClaw Serverless is running."
echo ""
echo "=== Access ==="
echo "  Wake Proxy:   http://localhost:8080"
echo "  Health check: curl http://localhost:8080/healthz"
echo "  List pods:    curl http://localhost:8080/api/pods"
echo "  Wake a user:  curl http://localhost:8080/user123/healthz"
echo "    (first request creates the pod; expect ~6s cold start)"
echo ""
echo "=== Management ==="
echo "  Watch pods:   kubectl -n $NAMESPACE get pods -w"
echo "  Logs:         kubectl -n $NAMESPACE logs -l app=wake-proxy -f"
echo "  Tear down:    kind delete cluster --name $CLUSTER_NAME"
echo ""
