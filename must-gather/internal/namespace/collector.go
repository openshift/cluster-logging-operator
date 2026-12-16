package namespace

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/openshift/cluster-logging-operator/must-gather/internal/api"
	"github.com/openshift/cluster-logging-operator/must-gather/internal/client"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	// Maximum concurrent goroutines for namespace collection
	maxConcurrentNamespaces = 5
	// Maximum concurrent goroutines for resource collection per namespace
	maxConcurrentResources = 10
	// Maximum concurrent goroutines for pod log collection per namespace
	maxConcurrentPods = 10
)

// Collector collects namespace-scoped resources
type Collector struct {
	client       *client.Client
	logger       api.Logger
	namespaces   []string
	destDir      api.Path
	sinceSeconds *int64
	sinceTime    *metav1.Time

	podLogsSinceSeconds *int64
}

// NewCollector creates a new namespace resource collector
func NewCollector(c *client.Client, logger api.Logger, namespaces []string, destDir api.Path, sinceSeconds *int64, sinceTime *metav1.Time, podLogsSinceSeconds *int64) *Collector {
	return &Collector{
		client:       c,
		logger:       logger,
		namespaces:   namespaces,
		destDir:      destDir,
		sinceSeconds: sinceSeconds,
		sinceTime:    sinceTime,

		podLogsSinceSeconds: podLogsSinceSeconds,
	}
}

// Name returns the name of this collector
func (n *Collector) Name() string {
	return "NamespaceCollector"
}

// Collect performs the collection of namespace-scoped resources
func (n *Collector) Collect(ctx context.Context, gvrs ...schema.GroupVersionResource) error {
	defer n.logger.Begin("inspecting namespaced resources...")()

	// Append any additional GVRs provided as arguments
	namespacedResources := append(defaultNamespacedResources, gvrs...)

	var wg sync.WaitGroup
	// Semaphore to limit concurrent namespace processing
	namespaceSem := make(chan struct{}, maxConcurrentNamespaces)

	namespacesPath := n.destDir.Add("namespaces")
	for _, ns := range n.namespaces {
		wg.Add(1)
		namespaceSem <- struct{}{} // Acquire semaphore
		go func(namespace string) {
			defer wg.Done()
			defer func() { <-namespaceSem }() // Release semaphore
			defer n.logger.Begin("-- inspecting namespace %s ...", namespace)()

			// First collect the namespace itself
			nsDir := namespacesPath.Add(namespace)

			if err := n.client.GetResource(ctx, nsGVR, "", namespace, nsDir.Add("namespace.yaml")); err != nil {
				n.logger.Warn("Failed to collect namespace %s: %v", namespace, err)
				return
			}

			// Collect resources in the namespace in parallel
			var resourceWg sync.WaitGroup
			// Semaphore to limit concurrent resource collection
			resourceSem := make(chan struct{}, maxConcurrentResources)
			for _, gvr := range namespacedResources {
				resourceWg.Add(1)
				resourceSem <- struct{}{} // Acquire semaphore
				go func(g schema.GroupVersionResource) {
					defer resourceWg.Done()
					defer func() { <-resourceSem }() // Release semaphore

					// Use "core" for core resources (empty group) to match reference structure
					resourceDir := nsDir
					group := g.Group
					if group == "" {
						resourceDir = resourceDir.Add("core")
					}
					if err := n.client.ListResources(ctx, g, namespace, resourceDir.ForResource(g), metav1.ListOptions{}); err != nil {
						// Some resources may not exist in all namespaces, just log and continue
						n.logger.Info("Skipped %s in namespace %s: %v", g.Resource, namespace, err)
					}
				}(gvr)
			}
			resourceWg.Wait()

			// Collect pod logs for all pods in the namespace
			n.logger.Log("-- Collecting pod logs for namespace %s ...", namespace)
			if err := n.collectPodLogs(ctx, namespace, nsDir); err != nil {
				n.logger.Warn("Failed to collect pod logs for namespace %s: %v", namespace, err)
			}
		}(ns)
	}

	wg.Wait()

	return nil
}

// collectPodLogs collects logs for all pods in a namespace
func (n *Collector) collectPodLogs(ctx context.Context, namespace string, nsDir api.Path) error {
	// Get all pods in the namespace
	pods, err := n.client.KubernetesClient.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("failed to list pods: %w", err)
	}

	var wg sync.WaitGroup
	// Semaphore to limit concurrent pod log collection
	podSem := make(chan struct{}, maxConcurrentPods)
	for _, pod := range pods.Items {
		wg.Add(1)
		podSem <- struct{}{} // Acquire semaphore
		go func(p corev1.Pod) {
			defer wg.Done()
			defer func() { <-podSem }() // Release semaphore

			podsDir := nsDir.Add("core", "pods")
			podDir := podsDir.Add(p.Name)

			// Save pod YAML
			podYamlPath := podsDir.Add(fmt.Sprintf("%s.yaml", p.Name))
			if err := n.client.WriteResourceToFile(&p, podYamlPath); err != nil {
				n.logger.Warn("Failed to save pod YAML for %s: %v", p.Name, err)
			}

			// Collect logs for each container
			for _, container := range p.Spec.Containers {
				containerDir := podDir.Add(container.Name, "logs")

				// Collect current logs
				if err := n.collectContainerLog(ctx, namespace, p.Name, container.Name, containerDir, "current.log", false); err != nil {
					n.logger.Info("Failed to get current logs for pod %s container %s: %v", p.Name, container.Name, err)
				}

				// Collect previous logs (from restarts)
				if err := n.collectContainerLog(ctx, namespace, p.Name, container.Name, containerDir, "previous.log", true); err != nil {
					// Previous logs may not exist if the container hasn't restarted, don't log as warning
					continue
				}
			}

			// Collect logs for init containers if any
			for _, container := range p.Spec.InitContainers {
				containerDir := podDir.Add(container.Name, "logs")

				// Collect current logs
				if err := n.collectContainerLog(ctx, namespace, p.Name, container.Name, containerDir, "current.log", false); err != nil {
					n.logger.Info("Failed to get current logs for init container %s in pod %s: %v", container.Name, p.Name, err)
				}

				// Collect previous logs (from restarts)
				if err := n.collectContainerLog(ctx, namespace, p.Name, container.Name, containerDir, "previous.log", true); err != nil {
					// Previous logs may not exist if the container hasn't restarted
					continue
				}
			}
		}(pod)
	}

	wg.Wait()
	return nil
}

// collectContainerLog collects a single container log
func (n *Collector) collectContainerLog(ctx context.Context, namespace, podName, containerName string, destDir api.Path, filename string, previous bool) error {
	// MUST_GATHER_POD_LOGS_SINCE applies to pod logs only; the collector's shared
	// sinceSeconds/sinceTime fields are left unchanged for any other use.
	logSinceSeconds, logSinceTime := n.sinceSeconds, n.sinceTime
	if n.podLogsSinceSeconds != nil {
		logSinceSeconds, logSinceTime = n.podLogsSinceSeconds, nil
	}

	logOpts := &corev1.PodLogOptions{
		Container: containerName,
		Previous:  previous,
		// Timestamps restores per-line RFC3339 prefixes, matching the previous
		// `oc adm inspect`-based gather (LOG-10434).
		Timestamps:   true,
		SinceSeconds: logSinceSeconds,
		SinceTime:    logSinceTime,
	}

	req := n.client.KubernetesClient.CoreV1().Pods(namespace).GetLogs(podName, logOpts)
	logs, err := req.Stream(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err := logs.Close(); err != nil {
			n.logger.Warn("Failed to close log stream for pod %s container %s: %v", podName, containerName, err)
		}
	}()

	// Create destination directory
	if err := destDir.MkdirAll(); err != nil {
		return err
	}

	// Create destination file
	logFilePath := destDir.Add(filename)
	logFile, err := os.Create(logFilePath.String())
	if err != nil {
		return fmt.Errorf("failed to create log file: %w", err)
	}
	defer func() {
		if err := logFile.Close(); err != nil {
			n.logger.Warn("Failed to close log file %s: %v", logFilePath.String(), err)
		}
	}()

	// Stream logs directly to file without buffering in memory.
	// An empty log file is kept on purpose: it shows the container was collected but
	// wrote nothing in the requested window, matching the previous `oc adm inspect` gather.
	if _, err := io.Copy(logFile, logs); err != nil {
		return fmt.Errorf("failed to write logs: %w", err)
	}

	return nil
}
