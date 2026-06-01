#!/usr/bin/env bash
# Tear down the local kind cluster.
set -euo pipefail
CLUSTER_NAME="openclaw-serverless"

echo "Deleting kind cluster '${CLUSTER_NAME}'..."
kind delete cluster --name "$CLUSTER_NAME"
echo "Done."
