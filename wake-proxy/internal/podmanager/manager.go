// Package podmanager handles the lifecycle of per-user OpenClaw pods:
// creation, PVC provisioning, readiness watching, and state tracking.
package podmanager

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/openclaw-serverless/wake-proxy/internal/config"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
)

// PodStatus enumerates the lifecycle states of a user pod.
type PodStatus string

const (
	StatusCreating    PodStatus = "creating"
	StatusReady       PodStatus = "ready"
	StatusTerminating PodStatus = "terminating"
)

// PodState tracks a single user pod's lifecycle.
type PodState struct {
	UserID       string
	PodName      string
	PodIP        string
	Status       PodStatus
	LastActivity time.Time
	ReadyCh      chan struct{} // closed when pod reaches StatusReady
}

// Manager coordinates creation, readiness watching, and lookup for user pods.
type Manager struct {
	cfg    config.Config
	client kubernetes.Interface
	logger *slog.Logger

	mu   sync.RWMutex
	pods map[string]*PodState // userID → state
}

// New creates a pod manager.
func New(cfg config.Config, client kubernetes.Interface, logger *slog.Logger) *Manager {
	return &Manager{
		cfg:    cfg,
		client: client,
		logger: logger,
		pods:   make(map[string]*PodState),
	}
}

// ---------- public API ----------

// EnsurePod returns a ready PodState, creating the pod if necessary.
// It blocks until the pod is ready or the context / buffer timeout expires.
func (m *Manager) EnsurePod(ctx context.Context, userID string) (*PodState, error) {
	m.mu.RLock()
	state, exists := m.pods[userID]
	m.mu.RUnlock()

	if exists && state.Status == StatusReady {
		return state, nil
	}
	if exists && state.Status == StatusCreating {
		return m.waitForReady(ctx, state)
	}
	return m.createPod(ctx, userID)
}

// TouchActivity bumps the last-activity timestamp for a user.
func (m *Manager) TouchActivity(userID string) {
	m.mu.Lock()
	if s, ok := m.pods[userID]; ok {
		s.LastActivity = time.Now()
	}
	m.mu.Unlock()
}

// Snapshot returns a copy of all tracked pod states (safe for concurrent reads).
func (m *Manager) Snapshot() []PodState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PodState, 0, len(m.pods))
	for _, s := range m.pods {
		out = append(out, *s)
	}
	return out
}

// IdlePods returns user IDs whose pods have been idle longer than the configured timeout.
func (m *Manager) IdlePods() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var ids []string
	for uid, s := range m.pods {
		if s.Status == StatusReady && time.Since(s.LastActivity) > m.cfg.IdleTimeout {
			ids = append(ids, uid)
		}
	}
	return ids
}

// DeletePod terminates a user pod and removes it from tracking.
func (m *Manager) DeletePod(ctx context.Context, userID string) error {
	m.mu.Lock()
	state, exists := m.pods[userID]
	if !exists {
		m.mu.Unlock()
		return nil
	}
	state.Status = StatusTerminating
	m.mu.Unlock()

	m.logger.Info("deleting pod", "user", userID, "pod", state.PodName,
		"idle_for", time.Since(state.LastActivity).Round(time.Second))

	grace := int64(30)
	err := m.client.CoreV1().Pods(m.cfg.Namespace).Delete(ctx, state.PodName, metav1.DeleteOptions{
		GracePeriodSeconds: &grace,
	})
	if err != nil && !errors.IsNotFound(err) {
		return err
	}

	m.mu.Lock()
	delete(m.pods, userID)
	m.mu.Unlock()
	return nil
}

// SyncExisting discovers already-running user pods on startup so the proxy
// can resume tracking after a restart without orphaning pods.
func (m *Manager) SyncExisting(ctx context.Context) error {
	pods, err := m.client.CoreV1().Pods(m.cfg.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app=openclaw-user",
	})
	if err != nil {
		return err
	}

	for _, pod := range pods.Items {
		userID := pod.Labels["openclaw.ai/user-id"]
		if userID == "" {
			continue
		}
		if !isPodReady(&pod) {
			continue
		}
		ch := make(chan struct{})
		close(ch)
		m.pods[userID] = &PodState{
			UserID:       userID,
			PodName:      pod.Name,
			PodIP:        pod.Status.PodIP,
			Status:       StatusReady,
			LastActivity: time.Now(),
			ReadyCh:      ch,
		}
		m.logger.Info("synced existing pod", "user", userID, "pod", pod.Name)
	}
	m.logger.Info("sync complete", "pods_found", len(m.pods))
	return nil
}

// ---------- internal ----------

func (m *Manager) createPod(ctx context.Context, userID string) (*PodState, error) {
	m.mu.Lock()
	// double-check after write lock
	if state, exists := m.pods[userID]; exists {
		m.mu.Unlock()
		if state.Status == StatusReady {
			return state, nil
		}
		return m.waitForReady(ctx, state)
	}

	podName := fmt.Sprintf("openclaw-%s", userID)
	state := &PodState{
		UserID:       userID,
		PodName:      podName,
		Status:       StatusCreating,
		LastActivity: time.Now(),
		ReadyCh:      make(chan struct{}),
	}
	m.pods[userID] = state
	m.mu.Unlock()

	m.logger.Info("creating pod", "user", userID, "pod", podName)

	if err := m.ensurePVC(ctx, userID); err != nil {
		m.removePod(userID)
		return nil, fmt.Errorf("PVC creation failed: %w", err)
	}

	spec := m.buildPodSpec(userID, podName)
	if _, err := m.client.CoreV1().Pods(m.cfg.Namespace).Create(ctx, spec, metav1.CreateOptions{}); err != nil && !errors.IsAlreadyExists(err) {
		m.removePod(userID)
		return nil, fmt.Errorf("pod creation failed: %w", err)
	}

	go m.watchPodReady(context.Background(), state)
	return m.waitForReady(ctx, state)
}

func (m *Manager) ensurePVC(ctx context.Context, userID string) error {
	name := fmt.Sprintf("openclaw-data-%s", userID)

	if _, err := m.client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace).Get(ctx, name, metav1.GetOptions{}); err == nil {
		return nil
	} else if !errors.IsNotFound(err) {
		return err
	}

	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: m.cfg.Namespace,
			Labels: map[string]string{
				"app":                 "openclaw-user",
				"openclaw.ai/user-id": userID,
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: &m.cfg.PVCStorageClass,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse(m.cfg.PVCStorageSize),
				},
			},
		},
	}
	_, err := m.client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace).Create(ctx, pvc, metav1.CreateOptions{})
	return err
}

func (m *Manager) buildPodSpec(userID, podName string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: m.cfg.Namespace,
			Labels: map[string]string{
				"app":                   "openclaw-user",
				"openclaw.ai/component": "user-pod",
				"openclaw.ai/user-id":   userID,
			},
		},
		Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: int64Ptr(30),
			Containers: []corev1.Container{{
				Name:            "openclaw",
				Image:           m.cfg.OpenClawImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"node", "dist/index.js", "gateway", "--allow-unconfigured", "--port", "18789", "--bind", "lan"},
				Ports:           []corev1.ContainerPort{{Name: "gateway", ContainerPort: 18789}},
				Env: []corev1.EnvVar{
					{Name: "NODE_ENV", Value: "production"},
					{Name: "OPENCLAW_STATE_DIR", Value: "/data"},
					{Name: "NODE_OPTIONS", Value: "--max-old-space-size=768"},
					{Name: "OPENAI_API_KEY", Value: m.cfg.OpenAIAPIKey},
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse(m.cfg.PodCPURequest),
						corev1.ResourceMemory: resource.MustParse(m.cfg.PodMemRequest),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse(m.cfg.PodCPULimit),
						corev1.ResourceMemory: resource.MustParse(m.cfg.PodMemLimit),
					},
				},
				VolumeMounts: []corev1.VolumeMount{{Name: "user-data", MountPath: "/data"}},
				ReadinessProbe: &corev1.Probe{
					ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
						Path: "/healthz",
						Port: intstr.FromInt32(18789),
					}},
					InitialDelaySeconds: 2,
					PeriodSeconds:       3,
					FailureThreshold:    30,
				},
				LivenessProbe: &corev1.Probe{
					ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
						Path: "/healthz",
						Port: intstr.FromInt32(18789),
					}},
					InitialDelaySeconds: 15,
					PeriodSeconds:       10,
				},
				Lifecycle: &corev1.Lifecycle{
					PreStop: &corev1.LifecycleHandler{
						Exec: &corev1.ExecAction{Command: []string{"/bin/sh", "-c", "sleep 5"}},
					},
				},
			}},
			Volumes: []corev1.Volume{{
				Name: "user-data",
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
						ClaimName: fmt.Sprintf("openclaw-data-%s", userID),
					},
				},
			}},
		},
	}
}

func (m *Manager) watchPodReady(ctx context.Context, state *PodState) {
	deadline := time.After(m.cfg.BufferTimeout)

	err := wait.PollUntilContextCancel(ctx, 2*time.Second, true, func(ctx context.Context) (bool, error) {
		select {
		case <-deadline:
			return false, fmt.Errorf("timeout waiting for pod %s", state.PodName)
		default:
		}

		pod, err := m.client.CoreV1().Pods(m.cfg.Namespace).Get(ctx, state.PodName, metav1.GetOptions{})
		if err != nil {
			return false, nil
		}

		if isPodReady(pod) {
			m.mu.Lock()
			state.PodIP = pod.Status.PodIP
			state.Status = StatusReady
			m.mu.Unlock()
			close(state.ReadyCh)
			m.logger.Info("pod ready", "user", state.UserID, "pod", state.PodName, "ip", pod.Status.PodIP)
			return true, nil
		}
		return false, nil
	})

	if err != nil {
		m.logger.Error("pod failed to become ready", "user", state.UserID, "error", err)
		m.removePod(state.UserID)
		_ = m.client.CoreV1().Pods(m.cfg.Namespace).Delete(context.Background(), state.PodName, metav1.DeleteOptions{})
	}
}

func (m *Manager) waitForReady(ctx context.Context, state *PodState) (*PodState, error) {
	select {
	case <-state.ReadyCh:
		if state.Status == StatusReady {
			return state, nil
		}
		return nil, fmt.Errorf("pod failed to start")
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(m.cfg.BufferTimeout):
		return nil, fmt.Errorf("timeout waiting for pod ready (%s)", m.cfg.BufferTimeout)
	}
}

func (m *Manager) removePod(userID string) {
	m.mu.Lock()
	delete(m.pods, userID)
	m.mu.Unlock()
}

// ---------- helpers ----------

func isPodReady(pod *corev1.Pod) bool {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func int64Ptr(i int64) *int64 { return &i }

// IdleSeconds returns how long since last activity.
func (s *PodState) IdleSeconds() float64 {
	return time.Since(s.LastActivity).Seconds()
}

// StartWatcher watches for pod deletions/failures and cleans up stale state.
// This handles the case where pods are deleted externally (kubectl delete, node failure).
func (m *Manager) StartWatcher(ctx context.Context) {
	go m.watchLoop(ctx)
}

func (m *Manager) watchLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.reconcile(ctx)
		}
	}
}

// reconcile checks each tracked pod still exists and is healthy in K8s.
func (m *Manager) reconcile(ctx context.Context) {
	m.mu.RLock()
	tracked := make(map[string]*PodState, len(m.pods))
	for k, v := range m.pods {
		tracked[k] = v
	}
	m.mu.RUnlock()

	for userID, state := range tracked {
		if state.Status == StatusCreating || state.Status == StatusTerminating {
			continue
		}

		pod, err := m.client.CoreV1().Pods(m.cfg.Namespace).Get(ctx, state.PodName, metav1.GetOptions{})
		if errors.IsNotFound(err) {
			m.logger.Info("pod vanished externally, removing from tracking", "user", userID, "pod", state.PodName)
			m.removePod(userID)
			continue
		}
		if err != nil {
			continue // transient error, retry next tick
		}

		// Check if pod failed (CrashLoopBackOff, Error, etc.)
		if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
			m.logger.Info("pod in terminal state, removing", "user", userID, "phase", pod.Status.Phase)
			m.removePod(userID)
			// Clean up the dead pod
			_ = m.client.CoreV1().Pods(m.cfg.Namespace).Delete(ctx, state.PodName, metav1.DeleteOptions{})
			continue
		}

		// Check if pod lost readiness (e.g., liveness probe failure causing restart)
		if !isPodReady(pod) && state.Status == StatusReady {
			m.logger.Warn("pod lost readiness, removing from tracking", "user", userID, "pod", state.PodName)
			m.removePod(userID)
		}
	}
}
