package support

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	corev1 "k8s.io/api/core/v1"

	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/test/helpers/oc"
)

// hostnameLabel is the node label a rung's nodeSelector matches.
const hostnameLabel = "kubernetes.io/hostname"

// Node is a node rungs can be pinned to.
type Node struct {
	Name string
	// Hostname is the node's kubernetes.io/hostname label (the node name when
	// the label is missing), which the rung's nodeSelector matches.
	Hostname string
}

// nodesJSONRun returns `oc get nodes -o json`. Injectable for tests.
var nodesJSONRun = func() (string, error) {
	return oc.Literal().From("oc get nodes -o json").Run()
}

// ResolveNodes returns the nodes to run rungs on. With requested names
// (BENCHMARK_NODES) it returns exactly those, in that order, and fails if one
// is unknown, not Ready, unschedulable, or listed twice. With none it returns
// every Ready, schedulable worker without a NoSchedule/NoExecute taint.
func ResolveNodes(requested []string) ([]Node, error) {
	out, err := nodesJSONRun()
	if err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	var list corev1.NodeList
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("parsing node list: %w", err)
	}
	byName := map[string]corev1.Node{}
	for _, n := range list.Items {
		byName[n.Name] = n
	}

	if len(requested) > 0 {
		seen := map[string]bool{}
		nodes := make([]Node, 0, len(requested))
		for _, name := range requested {
			if seen[name] {
				return nil, fmt.Errorf("BENCHMARK_NODES: node %q listed more than once", name)
			}
			seen[name] = true
			n, ok := byName[name]
			switch {
			case !ok:
				return nil, fmt.Errorf("BENCHMARK_NODES: node %q not found", name)
			case !nodeReady(n):
				return nil, fmt.Errorf("BENCHMARK_NODES: node %q is not Ready", name)
			case n.Spec.Unschedulable:
				return nil, fmt.Errorf("BENCHMARK_NODES: node %q is unschedulable (cordoned)", name)
			}
			nodes = append(nodes, toNode(n))
		}
		return nodes, nil
	}

	var nodes []Node
	for _, n := range list.Items {
		if _, worker := n.Labels["node-role.kubernetes.io/worker"]; !worker {
			continue
		}
		if !nodeReady(n) || n.Spec.Unschedulable || hasSchedulingTaint(n) {
			continue
		}
		nodes = append(nodes, toNode(n))
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("no ready, schedulable worker nodes found; set BENCHMARK_NODES")
	}
	return nodes, nil
}

func toNode(n corev1.Node) Node {
	host := n.Labels[hostnameLabel]
	if host == "" {
		host = n.Name
	}
	return Node{Name: n.Name, Hostname: host}
}

func nodeReady(n corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

func hasSchedulingTaint(n corev1.Node) bool {
	for _, t := range n.Spec.Taints {
		if t.Effect == corev1.TaintEffectNoSchedule || t.Effect == corev1.TaintEffectNoExecute {
			return true
		}
	}
	return false
}

// NodeNames lists the nodes' names, for logging.
func NodeNames(nodes []Node) []string {
	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}
	return names
}

// NodeVisitor pins the framework pod to node via a nodeSelector on its
// hostname label. A zero Node leaves the pod unpinned.
func NodeVisitor(node Node) runtime.PodBuilderVisitor {
	return func(b *runtime.PodBuilder) error {
		if node.Hostname == "" {
			return nil
		}
		if b.Pod.Spec.NodeSelector == nil {
			b.Pod.Spec.NodeSelector = map[string]string{}
		}
		b.Pod.Spec.NodeSelector[hostnameLabel] = node.Hostname
		return nil
	}
}

// RunOnNodes runs jobs 0..jobs-1 with one worker per node. Each worker takes
// the next job index from a shared queue, so jobs start in order and each node
// runs one job at a time.
//
// A job that panics stops its worker, since its node may be broken; the other
// workers finish the queue. A failed Gomega assertion is such a panic, and
// Ginkgo has already recorded the failure before panicking. RunOnNodes
// returns one error per panicked job, plus one naming any jobs left unrun
// because every worker stopped.
func RunOnNodes(nodes []Node, jobs int, run func(job int, node Node)) []error {
	queue := make(chan int, jobs)
	for i := 0; i < jobs; i++ {
		queue <- i
	}
	close(queue)

	var (
		mu   sync.Mutex
		errs []error
		wg   sync.WaitGroup
	)
	for _, node := range nodes {
		wg.Add(1)
		go func(node Node) {
			defer wg.Done()
			for job := range queue {
				if err := runRecovered(job, node, run); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
					return
				}
			}
		}(node)
	}
	wg.Wait()

	if left := len(queue); left > 0 {
		errs = append(errs, fmt.Errorf("%d job(s) not run: every node stopped after a failure", left))
	}
	return errs
}

// ForEachNode runs fn once on every node, all concurrently, and waits for
// them all. A node whose fn panics (including a failed Gomega assertion,
// which Ginkgo has already recorded) is reported as an error; the others run
// to completion. The single-container suite uses it to climb one ladder per
// node.
func ForEachNode(nodes []Node, fn func(node Node)) []error {
	var (
		mu   sync.Mutex
		errs []error
		wg   sync.WaitGroup
	)
	for _, node := range nodes {
		wg.Add(1)
		go func(node Node) {
			defer wg.Done()
			if err := runRecovered(0, node, func(int, Node) { fn(node) }); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("node %s: %w", node.Name, errors.Unwrap(err)))
				mu.Unlock()
			}
		}(node)
	}
	wg.Wait()
	return errs
}

func runRecovered(job int, node Node, run func(int, Node)) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("job %d on node %s failed: %w", job, node.Name, fmt.Errorf("%v", r))
		}
	}()
	run(job, node)
	return nil
}
