package security

import (
	"context"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"time"

	internalruntime "github.com/openshift/cluster-logging-operator/internal/runtime"
	obsruntime "github.com/openshift/cluster-logging-operator/internal/runtime/observability"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	log "github.com/ViaQ/logerr/v2/log/static"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	framework "github.com/openshift/cluster-logging-operator/test/framework/e2e"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/test/helpers/oc"
)

var _ = Describe("Tests of collector container security stance", func() {

	const (
		namespace = constants.OpenshiftNS
		name      = constants.CollectorName
		// A collector that survives this long is past the startup burst of
		// node-log ingestion that can OOMKill it while its pod status still
		// reports Running/Ready.
		collectorStabilityWindow = 15 * time.Second
	)

	var (
		collector      string
		e2e            *framework.E2ETestFramework
		serviceAccount *corev1.ServiceAccount
		err            error
		// podOrContainerMissing matches exec failures caused by the target pod
		// or container disappearing (e.g. the pod was deleted mid-test by a
		// rollout or node drain). It deliberately does not match command-level
		// "not found" errors such as a missing executable.
		podOrContainerMissing = regexp.MustCompile(`container not found|cannot exec into a container in a terminated state|pods "[^"]+" not found`)
		// Only exec into a container that is past its startup window; see
		// collectorStabilityWindow.
		selectCollectorPod = func(namespace string) string {
			labelSelector := fmt.Sprintf("%s=%s", constants.LabelK8sComponent, constants.CollectorName)
			collector = ""
			Eventually(func(g Gomega) string {
				pods, err := e2e.KubeClient.CoreV1().Pods(namespace).List(context.TODO(), metav1.ListOptions{
					LabelSelector: labelSelector,
				})
				g.Expect(err).ToNot(HaveOccurred(), "Exp. to retrieve pods associated with the deployment")
				g.Expect(pods.Items).ToNot(BeEmpty(), fmt.Sprintf("Exp. to find deployed collector pods in %q with label %q", namespace, labelSelector))
				for _, p := range pods.Items {
					if p.DeletionTimestamp != nil || p.Status.Phase != corev1.PodRunning {
						continue
					}
					for _, cs := range p.Status.ContainerStatuses {
						if cs.Name != constants.CollectorName || !cs.Ready {
							continue
						}
						if running := cs.State.Running; running != nil && time.Since(running.StartedAt.Time) >= collectorStabilityWindow {
							collector = p.Name
							return collector
						}
					}
				}
				return ""
			}, 5*time.Minute, 1*time.Second).ShouldNot(BeEmpty(), fmt.Sprintf("Exp. to find a stable collector pod in %q with label %q; verify collector pods are not crash-looping", namespace, labelSelector))
			return collector
		}
		runInCollectorContainer = func(command string, args ...string) (string, error) {
			const maxAttempts = 3
			var result string
			var err error
			for attempt := 1; attempt <= maxAttempts; attempt++ {
				result, err = oc.Exec().WithNamespace(namespace).Pod(collector).Container(name).WithCmd(command, args...).RunFor(time.Second * 15)
				if err == nil || attempt == maxAttempts || !podOrContainerMissing.MatchString(result+fmt.Sprint(err)) {
					return result, err
				}
				log.V(3).Info("Collector pod or container missing during exec; re-resolving collector pod", "pod", collector, "command", command)
				collector = selectCollectorPod(namespace)
			}
			return result, err
		}
		checkMountReadOnly = func(mount string) {
			touchFile := mount + "/1"
			result, err := runInCollectorContainer("touch", touchFile)
			if err != nil && strings.Contains(result, "No such file or directory") {
				log.V(0).Info("Mount path does not exist on this node, skipping read-only check", "mount", mount)
				return
			}
			Expect(result).To(MatchRegexp("touch:.cannot.*touch.*" + touchFile + ".*Read-only file system"))
			Expect(err).To(MatchError(ContainSubstring("exit status 1")))
		}

		verifyNamespaceLabels = func() {
			labels, err := oc.Get().Resource("namespaces", namespace).OutputJsonpath("{.metadata.labels}").Run()
			Expect(err).To(BeNil())
			// In ocp 4.12+ only enforce is required
			expMatch := fmt.Sprintf(`{.*"%s":"%s".*}`, constants.PodSecurityLabelEnforce, constants.PodSecurityLabelValue)
			Expect(labels).To(MatchRegexp(expMatch), "Expected label to be found")
		}
	)

	AfterEach(func() {
		e2e.Cleanup()
		e2e.WaitForCleanupCompletion(namespace, []string{name})
	}, framework.DefaultCleanUpTimeout)

	It("should have tight security settings", func() {
		_, filename, _, _ := runtime.Caller(0)
		log.Info("Running ", "filename", filename)
		e2e = framework.NewE2ETestFramework()

		if serviceAccount, err = e2e.BuildAuthorizationFor(namespace, name).
			AllowClusterRole(framework.ClusterRoleCollectInfrastructureLogs).
			AllowClusterRole(framework.ClusterRoleCollectApplicationLogs).
			AllowClusterRole(framework.ClusterRoleCollectAuditLogs).Create(); err != nil {
			Fail(err.Error())
		}

		forwarder := obsruntime.NewClusterLogForwarder(namespace, name, internalruntime.Initialize,
			func(clf *obs.ClusterLogForwarder) {
				clf.Spec = obs.ClusterLogForwarderSpec{
					// Custom-named inputs that ingest no container logs: this
					// test only checks the collector's security stance, and
					// container-log ingestion against the unreachable sink
					// below OOMKills collectors on busy nodes. The mounts
					// under test depend on input types, not input names.
					Inputs: []obs.InputSpec{
						{
							Name: "no-container-logs",
							Type: obs.InputTypeApplication,
							Application: &obs.Application{
								Includes: []obs.NamespaceContainerSpec{{Namespace: "nonexistent"}},
							},
						},
						{
							Name: "node-logs",
							Type: obs.InputTypeInfrastructure,
							Infrastructure: &obs.Infrastructure{
								Sources: []obs.InfrastructureSource{obs.InfrastructureSourceNode},
							},
						},
					},
					Outputs: []obs.OutputSpec{
						{
							Name: "es",
							Type: obs.OutputTypeElasticsearch,
							Elasticsearch: &obs.Elasticsearch{
								Version: 6,
								URL:     "http://foo.bar.svc:24224",
							},
						},
					},
					Pipelines: []obs.PipelineSpec{
						{
							Name:       "infra-pipe",
							OutputRefs: []string{"es"},
							InputRefs:  []string{"no-container-logs", "node-logs", string(obs.InputTypeAudit)},
						},
					},
					ServiceAccount: obs.ServiceAccount{
						Name: serviceAccount.Name,
					},
				}
			})

		if err := e2e.CreateObservabilityClusterLogForwarder(forwarder); err != nil {
			Fail(fmt.Sprintf("Unable to create an instance of clusterlogforwarder: %v", err))
		}

		log.V(3).Info("Waiting for a stable number collectors to be ready")
		if err := e2e.WaitForDaemonSet(forwarder.Namespace, forwarder.Name); err != nil {
			Fail(fmt.Sprintf("Failed waiting for collector %s/%s to be ready: %v", forwarder.Namespace, forwarder.Name, err))
		}

		labelSelector := fmt.Sprintf("%s=%s", constants.LabelK8sComponent, constants.CollectorName)
		collector = selectCollectorPod(forwarder.Namespace)

		By("having all Linux capabilities disabled")
		result, err := runInCollectorContainer("getpcaps", "1")
		Expect(result).To(MatchRegexp(`^(Capabilities\sfor\s.)?1'?:\s=$`))
		Expect(err).NotTo(HaveOccurred())

		By("having all sysctls disabled")
		result, _ = runInCollectorContainer("/usr/sbin/sysctl", "net.ipv4.ip_local_port_range=0")
		Expect(result).To(Or(
			ContainSubstring("sysctl: no such file"),
			ContainSubstring("executable file `/usr/sbin/sysctl` not found"),
		))

		By("disabling privilege escalation")
		result, err = runInCollectorContainer("cat", "/proc/1/status")
		Expect(result).To(MatchRegexp("NoNewPrivs:\t1"))
		Expect(err).NotTo(HaveOccurred())

		By("mounting the root filesystem read-only")
		checkMountReadOnly("/")

		By("mounting the needed subdirectories of /var/log read-only")
		for _, d := range []string{"", "journal", "openshift-apiserver", "audit", "kube-apiserver", "pods", "oauth-apiserver"} {
			checkMountReadOnly("/var/log/" + d)
		}

		By("not running as a privileged container")
		result, err = oc.Get().WithNamespace(forwarder.Namespace).Pod().Selector(labelSelector).
			OutputJsonpath("{.items[0].spec.containers[0].securityContext.privileged}").Run()
		Expect(result).To(BeEmpty())
		Expect(err).NotTo(HaveOccurred())

		//TODO: fix me for vector buffered
		//	By("making sure on disk footprint is readable only to the collector")
		//	Eventually(func() (string, error) {
		//		return runInCollectorContainer("bash", "-ceuo", "pipefail", `stat --format=%a /var/lib/fluentd/es/* | sort -u`)
		//	}).
		//		WithTimeout(2*time.Minute).
		//		Should(Equal("600"), "Exp the data directory to have alternate permissions")

		// LOG-2620: containers violate PodSecurity for 4.12+
		By("making sure collector namespace has the pod security label")
		verifyNamespaceLabels()

	})
})
