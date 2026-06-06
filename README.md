# OpenClaw Serverless on Kubernetes

Run OpenClaw (personal AI assistant) in a serverless fashion on Kubernetes - wake on demand, hibernate when idle, restore state across cycles, cold-start under 60 seconds.

## Quick Start

```bash
./scripts/local-up.sh
```

Prerequisites: `docker`, `kind`, `kubectl`. The script handles everything else.

## What It Does

Each registered user gets an isolated OpenClaw pod that:
- **Wakes** when an inbound request arrives (HTTP, Telegram message)
- **Hibernates** after configurable idle timeout (default: 5 minutes)
- **Restores** full state from a persistent volume on next wake
- **Cold-starts** in ~6s locally, ~20s on cloud (EBS attach adds latency)

## Architecture

<img src="./images/image.png" width="600"/>

## Usage

### Local Development

```bash
# Bring up everything
./scripts/local-up.sh

# Wake a user pod
curl http://localhost:8080/myuser/healthz
# First request: ~6s (cold start)
# Subsequent: <100ms (warm)

# List active pods
curl http://localhost:8080/api/pods

# Watch pods come and go
kubectl -n openclaw-serverless get pods -w

# Run smoke test
./scripts/smoke-test.sh

# Tear down
./scripts/teardown.sh
```

### Production Deployment

1. Push images to your registry:
   ```bash
   docker tag openclaw-serverless/wake-proxy:latest your-registry/wake-proxy:v1
   docker tag openclaw-serverless/openclaw:latest your-registry/openclaw:v1
   docker push your-registry/wake-proxy:v1
   docker push your-registry/openclaw:v1
   ```

2. Create a production overlay in `k8s/overlays/prod/` with your storage class, image refs, and ingress host.

3. Apply:
   ```bash
   kubectl apply -k k8s/overlays/prod
   ```

### Configuration (Environment Variables)

| Variable | Default | Description |
|----------|---------|-------------|
| `NAMESPACE` | `openclaw-serverless` | K8s namespace |
| `OPENCLAW_IMAGE` | `openclaw-serverless/openclaw:latest` | OpenClaw container image |
| `IDLE_TIMEOUT` | `300` | Seconds before idle pod is reaped |
| `BUFFER_TIMEOUT` | `90` | Max seconds to wait for pod ready |
| `REAPER_INTERVAL` | `30` | Seconds between idle checks |
| `PVC_STORAGE_SIZE` | `1Gi` | Per-user volume size |
| `PVC_STORAGE_CLASS` | `standard` | Storage class for PVCs |
| `POD_CPU_REQUEST` | `250m` | CPU request per user pod |
| `POD_MEMORY_LIMIT` | `1536Mi` | Memory limit per user pod |
| `TELEGRAM_BOT_TOKEN` | (none) | Telegram bot token for wake-on-message |
| `OPENAI_API_KEY` | (none) | Passed to user pods for AI responses |

## API

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/healthz` | GET | Wake proxy health check |
| `/api/pods` | GET | List all active user pods |
| `/metrics` | GET | Prometheus-format metrics |
| `/{userID}/*` | ANY | Proxy to user's OpenClaw (wakes pod if needed) |

## Cold-Start Budget

| Phase | Local (Kind) | Cloud (EKS) |
|-------|-------------|-------------|
| Wake Proxy decision + K8s API | <1s | ~1s |
| Pod scheduling | <1s | ~2s |
| Image pull | 0s (pre-loaded) | 0s (DaemonSet pre-pull) |
| PVC mount | <1s (hostPath) | ~4s (EBS attach) |
| Node.js + OpenClaw boot | ~4s | ~8s |
| Readiness probe | ~1s | ~2s |
| **Total** | **~6s** | **~17-20s** |

## Cloud-Kubernetes Portability

This prototype runs on Kind locally but is designed for direct portability to any managed K8s:

| Concern | Local (Kind) | Production (EKS/GKE/AKS) |
|---------|-------------|--------------------------|
| Storage | hostPath (default StorageClass) | EBS gp3 / Persistent Disk / Azure Disk |
| Image pull | `kind load docker-image` | ECR/GCR/ACR with DaemonSet pre-pull |
| Ingress | NodePort on 30080 → localhost:8080 | ALB/NLB + Ingress controller |
| TLS | None | cert-manager + Let's Encrypt |
| Replicas | 1 (single node) | 3 wake-proxy + Karpenter for user pods |
| Telegram | Long-polling from wake-proxy | Same, with leader election for HA |

**To deploy on EKS:**
1. Create a production overlay at `k8s/overlays/prod/`
2. Set `PVC_STORAGE_CLASS` to `gp3` (or your StorageClass)
3. Set `OPENCLAW_IMAGE` to your ECR image URI
4. Add an Ingress resource with your domain
5. Configure `TELEGRAM_BOT_TOKEN` and `OPENAI_API_KEY` via K8s Secrets
6. Apply: `kubectl apply -k k8s/overlays/prod`

No code changes required - only configuration.

## Drawbacks & Gotchas

1. **Single-replica Telegram poller** - only one wake-proxy instance can poll Telegram. Leader election (K8s Lease API) needed for HA.
2. **Message loss during cold start** - the message that triggers the wake is consumed by the proxy's `getUpdates` and not replayed to OpenClaw. User must resend after pod is ready.
3. **Bare pods, not Deployments** - no built-in replica management or rolling updates for user pods. Intentional (one pod per user), but means we handle crash recovery in the proxy.
4. **EBS volume limits** - at >5,000 users per AZ, you hit AWS account limits on EBS volumes. Needs limit increase or switch to EFS.
5. **No cross-replica state** - pod tracking is in-memory per wake-proxy replica. If the proxy restarts, `SyncExisting()` rediscovers pods from K8s API, but there's a brief gap.
6. **OpenAI API key required** - without a funded key, the bot wakes pods but can't generate AI responses.

## Cost Estimate

At 1,000 registered users (100 concurrent peak, AWS EKS, Spot instances):

| Item | Monthly |
|------|---------|
| Compute (25 nodes, Spot) | ~$608 |
| Storage (1,000 × 1GB EBS) | ~$80 |
| Wake Proxy (3 × t3.small) | ~$45 |
| EKS control plane | ~$73 |
| **Total** | **~$806** |
| **Per registered user** | **~$0.81** |

Cost scales linearly with concurrent users. Storage is cheap; compute dominates.

## Teardown

```bash
kind delete cluster --name openclaw-serverless
```
