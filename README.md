# OpenClaw Serverless on Kubernetes

Run OpenClaw (personal AI assistant) in a serverless fashion on Kubernetes - wake on demand, hibernate when idle, restore state across cycles, cold-start under 60 seconds.

## Quick Start

```bash
./scripts/local-up.sh
```

Prerequisites: `docker`, `kind`, `kubectl`. The script handles everything else.

## What It Does

Each registered user gets an isolated OpenClaw pod that:
- **Wakes** when an inbound request arrives (webhook, API call)
- **Hibernates** after 5 minutes of inactivity (configurable)
- **Restores** full state from a persistent volume on next wake
- **Cold-starts** in ~20 seconds

## Architecture

<img src="./images/image.png" width="600"/>

## Usage

### Local Development

```bash
# Bring up everything
./scripts/local-up.sh

# Wake a user pod
curl http://localhost:8080/myuser/healthz
# First request: ~20s (cold start)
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
| `POD_MEMORY_LIMIT` | `512Mi` | Memory limit per user pod |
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

| Phase | Time |
|-------|------|
| Wake Proxy decision + K8s API | 1s |
| Pod scheduling | 2s |
| Image pull | 0s (pre-cached) |
| PVC mount | 4s |
| Node.js + OpenClaw boot | 11s |
| Readiness probe | 2s |
| **Total** | **~20s** |

## Teardown

```bash
kind delete cluster --name openclaw-serverless
```
