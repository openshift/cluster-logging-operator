package support

import (
	"errors"
	"sort"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"

	"github.com/openshift/cluster-logging-operator/internal/runtime"
)

// nodeListJSON renders a minimal `oc get nodes -o json` document.
func nodeListJSON(nodes ...string) string {
	return `{"items":[` + joinComma(nodes) + `]}`
}

func joinComma(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

func nodeJSON(name, hostname string, worker, ready, unschedulable bool, taint string) string {
	labels := `"kubernetes.io/hostname":"` + hostname + `"`
	if worker {
		labels += `,"node-role.kubernetes.io/worker":""`
	}
	status := "False"
	if ready {
		status = "True"
	}
	taints := ""
	if taint != "" {
		taints = `,"taints":[{"key":"` + taint + `","effect":"NoSchedule"}]`
	}
	unsched := "false"
	if unschedulable {
		unsched = "true"
	}
	return `{"metadata":{"name":"` + name + `","labels":{` + labels + `}},` +
		`"spec":{"unschedulable":` + unsched + taints + `},` +
		`"status":{"conditions":[{"type":"Ready","status":"` + status + `"}]}}`
}

var _ = Describe("ResolveNodes", func() {
	var saved func() (string, error)
	BeforeEach(func() { saved = nodesJSONRun })
	AfterEach(func() { nodesJSONRun = saved })

	serve := func(doc string) { nodesJSONRun = func() (string, error) { return doc, nil } }

	cluster := nodeListJSON(
		nodeJSON("w1", "w1-host", true, true, false, ""),
		nodeJSON("w2", "w2-host", true, true, false, ""),
		nodeJSON("w3-notready", "w3-host", true, false, false, ""),
		nodeJSON("w4-cordoned", "w4-host", true, true, true, ""),
		nodeJSON("w5-tainted", "w5-host", true, true, false, "dedicated"),
		nodeJSON("infra", "infra-host", false, true, false, ""),
	)

	It("discovers every ready, schedulable, untainted worker when none are requested", func() {
		serve(cluster)
		got, err := ResolveNodes(nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]Node{{Name: "w1", Hostname: "w1-host"}, {Name: "w2", Hostname: "w2-host"}}))
	})

	It("uses exactly the requested nodes, in the requested order", func() {
		serve(cluster)
		got, err := ResolveNodes([]string{"w2", "infra"})
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]Node{{Name: "w2", Hostname: "w2-host"}, {Name: "infra", Hostname: "infra-host"}}))
	})

	DescribeTable("rejects a requested node that cannot run a rung",
		func(name, want string) {
			serve(cluster)
			_, err := ResolveNodes([]string{"w1", name})
			Expect(err).To(MatchError(And(ContainSubstring(name), ContainSubstring(want))))
		},
		Entry("unknown", "nope", "not found"),
		Entry("not ready", "w3-notready", "not Ready"),
		Entry("cordoned", "w4-cordoned", "unschedulable"),
	)

	It("rejects a requested node listed twice", func() {
		serve(cluster)
		_, err := ResolveNodes([]string{"w1", "w1"})
		Expect(err).To(MatchError(ContainSubstring("more than once")))
	})

	It("fails when discovery finds no usable worker", func() {
		serve(nodeListJSON(nodeJSON("infra", "infra-host", false, true, false, "")))
		_, err := ResolveNodes(nil)
		Expect(err).To(MatchError(ContainSubstring("no ready, schedulable worker")))
	})

	It("falls back to the node name when the hostname label is missing", func() {
		serve(`{"items":[{"metadata":{"name":"w1","labels":{"node-role.kubernetes.io/worker":""}},"spec":{},"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`)
		got, err := ResolveNodes(nil)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]Node{{Name: "w1", Hostname: "w1"}}))
	})

	It("reports a failed node listing", func() {
		nodesJSONRun = func() (string, error) { return "", errors.New("forbidden") }
		_, err := ResolveNodes(nil)
		Expect(err).To(MatchError(ContainSubstring("forbidden")))
	})
})

var _ = Describe("NodeVisitor", func() {
	It("pins the pod to the node's hostname label", func() {
		pod := &corev1.Pod{}
		Expect(NodeVisitor(Node{Name: "w1", Hostname: "w1-host"})(runtime.NewPodBuilder(pod))).To(Succeed())
		Expect(pod.Spec.NodeSelector).To(Equal(map[string]string{"kubernetes.io/hostname": "w1-host"}))
	})

	It("leaves an unpinned pod alone", func() {
		pod := &corev1.Pod{}
		Expect(NodeVisitor(Node{})(runtime.NewPodBuilder(pod))).To(Succeed())
		Expect(pod.Spec.NodeSelector).To(BeEmpty())
	})
})

var _ = Describe("RunOnNodes", func() {
	nodes := []Node{{Name: "a", Hostname: "a"}, {Name: "b", Hostname: "b"}}

	It("runs every job once, in parallel across nodes", func() {
		var mu sync.Mutex
		ran := map[int]string{}
		active, peak := 0, 0
		errs := RunOnNodes(nodes, 6, func(job int, node Node) {
			mu.Lock()
			ran[job] = node.Name
			active++
			peak = max(peak, active)
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			active--
			mu.Unlock()
		})
		Expect(errs).To(BeEmpty())
		Expect(ran).To(HaveLen(6))
		Expect(peak).To(Equal(2), "one job per node at a time")
	})

	It("hands out jobs in queue order", func() {
		var mu sync.Mutex
		var started []int
		RunOnNodes(nodes[:1], 4, func(job int, _ Node) {
			mu.Lock()
			started = append(started, job)
			mu.Unlock()
		})
		Expect(started).To(Equal([]int{0, 1, 2, 3}))
	})

	It("stops a node whose job panics and lets the other nodes finish the queue", func() {
		var mu sync.Mutex
		var done []int
		errs := RunOnNodes(nodes, 5, func(job int, node Node) {
			if job == 0 { // whichever node picks job 0 stops
				panic("collector never became ready")
			}
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			done = append(done, job)
			mu.Unlock()
		})
		Expect(errs).To(HaveLen(1))
		Expect(errs[0]).To(MatchError(And(ContainSubstring("job 0 on node"), ContainSubstring("collector never became ready"))))
		sort.Ints(done)
		Expect(done).To(Equal([]int{1, 2, 3, 4}))
	})

	It("reports jobs left unrun when every node has stopped", func() {
		errs := RunOnNodes(nodes, 4, func(int, Node) { panic("boom") })
		Expect(errs).To(HaveLen(3)) // two panics, then one error naming the unrun jobs
		Expect(errs[2]).To(MatchError(ContainSubstring("2 job(s) not run")))
	})
})

var _ = Describe("ForEachNode", func() {
	nodes := []Node{{Name: "a", Hostname: "a"}, {Name: "b", Hostname: "b"}, {Name: "c", Hostname: "c"}}

	It("runs the function exactly once on every node, concurrently", func() {
		var mu sync.Mutex
		ran := map[string]int{}
		active, peak := 0, 0
		errs := ForEachNode(nodes, func(node Node) {
			mu.Lock()
			ran[node.Name]++
			active++
			peak = max(peak, active)
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			active--
			mu.Unlock()
		})
		Expect(errs).To(BeEmpty())
		Expect(ran).To(Equal(map[string]int{"a": 1, "b": 1, "c": 1}))
		Expect(peak).To(Equal(3))
	})

	It("reports a node whose function panics without stopping the others", func() {
		var mu sync.Mutex
		var done []string
		errs := ForEachNode(nodes, func(node Node) {
			if node.Name == "b" {
				panic("ladder failed")
			}
			mu.Lock()
			done = append(done, node.Name)
			mu.Unlock()
		})
		Expect(errs).To(HaveLen(1))
		Expect(errs[0]).To(MatchError(And(ContainSubstring("node b"), ContainSubstring("ladder failed"))))
		sort.Strings(done)
		Expect(done).To(Equal([]string{"a", "c"}))
	})
})
