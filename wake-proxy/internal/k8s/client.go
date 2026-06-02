// Package k8s provides a thin wrapper for creating the Kubernetes client.
package k8s

import (
	"fmt"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// NewClient creates a Kubernetes clientset. It tries in-cluster config first,
// then falls back to the default kubeconfig (useful for local development).
func NewClient() (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		// Fall back to kubeconfig for local dev
		cfg, err = clientcmd.BuildConfigFromFlags("", clientcmd.RecommendedHomeFile)
		if err != nil {
			return nil, fmt.Errorf("cannot build k8s config (tried in-cluster and kubeconfig): %w", err)
		}
	}
	return kubernetes.NewForConfig(cfg)
}
