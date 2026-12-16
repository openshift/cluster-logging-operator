package metrics

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	rbacv1 "k8s.io/api/rbac/v1"

	"github.com/openshift/cluster-logging-operator/test/framework/functional"
	testruntime "github.com/openshift/cluster-logging-operator/test/runtime/observability"
)

// truncationMarker matches the marker Vector appends to a line it truncates
// via max_line_bytes_action = "truncate" (see internal/generator/vector/input/audit.go).
const truncationMarker = "..TRUNCATED"

// fileLineTruncatedMetric is the internal event vector emits for every line it truncates
// via max_line_bytes_action = "truncate" (see counter!("file_line_truncated_total") in
// https://github.com/ViaQ/vector/commit/58652a1dba18f21d68bb5b56cbf34e211c053528,
// exposed on the Prometheus endpoint with vector's "vector_" namespace prefix).
const fileLineTruncatedMetric = "vector_file_line_truncated_total"

var _ = Describe("[Functional][Metrics] Oversized source logs", func() {

	var (
		framework            *functional.CollectorFunctionalFramework
		metricsReaderRole    *rbacv1.ClusterRole
		metricsReaderBinding *rbacv1.ClusterRoleBinding
		tokenReviewBinding   *rbacv1.ClusterRoleBinding
	)

	AfterEach(func() {
		if tokenReviewBinding != nil {
			_ = framework.Test.Delete(tokenReviewBinding)
		}
		if metricsReaderBinding != nil {
			_ = framework.Test.Delete(metricsReaderBinding)
		}
		if metricsReaderRole != nil {
			_ = framework.Test.Delete(metricsReaderRole)
		}
		framework.Cleanup()
	})

	BeforeEach(func() {
		framework = functional.NewCollectorFunctionalFramework()
		testruntime.NewClusterLogForwarderBuilder(framework.Forwarder).
			FromInput(obs.InputTypeAudit).
			ToHttpOutput()

		framework.VisitConfig = func(conf string) string {
			return strings.ReplaceAll(conf, "max_line_bytes = 3145728", "max_line_bytes = 256")
		}

		var err error
		metricsReaderRole, metricsReaderBinding, tokenReviewBinding, err = framework.SetupMetricsRBAC()
		Expect(err).To(BeNil(), "failed to set up metrics RBAC")
	})

	It("should truncate, not discard, source logs that exceed max_line_bytes", func() {
		Expect(framework.Deploy()).To(BeNil())

		auditLogFile := "/var/log/kube-apiserver/audit.log"

		// Write oversized lines (~1.5KB each, exceeding 256 byte limit) followed by a short line
		// in a single write so Vector processes them together in one read pass.
		longLine := functional.NewKubeAuditLog(time.Now())
		shortLine := `{"kind":"Event","apiVersion":"audit.k8s.io/v1","level":"Metadata"}`
		writeCmd := fmt.Sprintf(
			"mkdir -p %s && for i in $(seq 1 5); do echo '%s' >> %s; done && echo '%s' >> %s",
			"/var/log/kube-apiserver",
			strings.ReplaceAll(longLine, "'", "'\\''"),
			auditLogFile,
			shortLine,
			auditLogFile,
		)
		_, err := framework.RunCommand(constants.CollectorName, "bash", "-c", writeCmd)
		Expect(err).To(BeNil(), "failed to write audit log entries")

		var logLines []string
		Eventually(func() int {
			logLines, err = framework.ReadAuditLogsFrom(string(obs.OutputTypeHTTP))
			if err != nil {
				return 0
			}
			return len(logLines)
		}, 60*time.Second, 10*time.Second).Should(Equal(6),
			"expected all 6 written audit records to arrive truncated rather than be discarded")

		truncatedCount := 0
		for _, line := range logLines {
			if strings.Contains(line, truncationMarker) {
				truncatedCount++
			}
		}
		Expect(truncatedCount).To(Equal(5), "expected the 5 oversized lines to be truncated, and the short line left intact")

		// Vector must report the 5 truncations via its dedicated counter, not as discards.
		truncatedMetricLines, err := framework.CollectMetricLines(fileLineTruncatedMetric, fileLineTruncatedMetric, 30*time.Second)
		Expect(err).To(BeNil(), fmt.Sprintf("expected a %s metric to be reported", fileLineTruncatedMetric))
		Expect(truncatedMetricLines).ToNot(BeEmpty())

		discardedLines, _ := framework.CollectMetricLines("vector_component_discarded_events_total", "component_kind=\"source\"", time.Second)
		Expect(discardedLines).To(BeEmpty(), "expected no vector_component_discarded_events_total metric for any source")
	})
})
