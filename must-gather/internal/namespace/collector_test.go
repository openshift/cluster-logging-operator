package namespace

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/openshift/cluster-logging-operator/internal/utils"
	"github.com/openshift/cluster-logging-operator/must-gather/internal/api"
	"github.com/openshift/cluster-logging-operator/must-gather/internal/client"
)

var _ = Describe("collectContainerLog", func() {
	var (
		tmpDir  string
		destDir api.Path
	)

	BeforeEach(func() {
		var err error
		tmpDir, err = os.MkdirTemp("", "namespace-collector-test")
		Expect(err).ToNot(HaveOccurred())
		destDir = api.NewPath(tmpDir)
	})

	AfterEach(func() {
		Expect(os.RemoveAll(tmpDir)).To(Succeed())
	})

	// runAndCapture creates a collector with the given since options, calls collectContainerLog,
	// and returns the query parameters the Kubernetes client sent in the log request.
	runAndCapture := func(sinceSeconds *int64, sinceTime *metav1.Time, podLogsSinceSeconds *int64) url.Values {
		captured := make(chan url.Values, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			captured <- r.URL.Query()
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "log line 1\nlog line 2\n")
		}))
		defer server.Close()

		k8sClient, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
		Expect(err).ToNot(HaveOccurred())

		n := &Collector{
			client:       &client.Client{KubernetesClient: k8sClient},
			logger:       api.NewLogger(io.Discard),
			sinceSeconds: sinceSeconds,
			sinceTime:    sinceTime,

			podLogsSinceSeconds: podLogsSinceSeconds,
		}
		Expect(n.collectContainerLog(context.Background(), "test-ns", "test-pod", "test-container", destDir, "current.log", false)).To(Succeed())
		return <-captured
	}

	sinceTimePtr := func(s string) *metav1.Time {
		t, _ := time.Parse(time.RFC3339, s)
		return &metav1.Time{Time: t}
	}

	DescribeTable("honours since options in pod log requests",
		func(sinceSeconds *int64, sinceTime *metav1.Time, podLogsSinceSeconds *int64, wantSinceSeconds, wantSinceTimeSubstr string) {
			q := runAndCapture(sinceSeconds, sinceTime, podLogsSinceSeconds)
			Expect(q.Get("sinceSeconds")).To(Equal(wantSinceSeconds))
			if wantSinceTimeSubstr != "" {
				Expect(q.Get("sinceTime")).To(ContainSubstring(wantSinceTimeSubstr))
			} else {
				Expect(q.Get("sinceTime")).To(BeEmpty())
			}
		},
		Entry("no since configuration omits both params",
			(*int64)(nil), (*metav1.Time)(nil), (*int64)(nil), "", ""),
		Entry("SinceSeconds=300 sets sinceSeconds query param",
			utils.GetPtr(int64(300)), (*metav1.Time)(nil), (*int64)(nil), "300", ""),
		Entry("SinceTime sets sinceTime query param",
			(*int64)(nil), sinceTimePtr("2024-01-15T10:00:00Z"), (*int64)(nil), "", "2024-01-15T10:00:00"),
		Entry("PodLogsSinceSeconds=1 sets sinceSeconds query param",
			(*int64)(nil), (*metav1.Time)(nil), utils.GetPtr(int64(1)), "1", ""),
		Entry("PodLogsSinceSeconds overrides SinceSeconds for pod logs",
			utils.GetPtr(int64(86400)), (*metav1.Time)(nil), utils.GetPtr(int64(1)), "1", ""),
		Entry("PodLogsSinceSeconds overrides SinceTime for pod logs",
			(*int64)(nil), sinceTimePtr("2024-01-15T10:00:00Z"), utils.GetPtr(int64(1)), "1", ""),
	)

	It("does not change the collector's shared since fields", func() {
		sinceTime := sinceTimePtr("2024-01-15T10:00:00Z")
		_ = runAndCapture(nil, sinceTime, utils.GetPtr(int64(1)))
		Expect(sinceTime.Time.Format(time.RFC3339)).To(Equal("2024-01-15T10:00:00Z"))
	})

	It("keeps an empty log file when the container wrote nothing in the window", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		k8sClient, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
		Expect(err).ToNot(HaveOccurred())

		n := &Collector{
			client: &client.Client{KubernetesClient: k8sClient},
			logger: api.NewLogger(io.Discard),
		}
		Expect(n.collectContainerLog(context.Background(), "test-ns", "test-pod", "test-container", destDir, "current.log", false)).To(Succeed())

		info, err := os.Stat(destDir.Add("current.log").String())
		Expect(err).ToNot(HaveOccurred())
		Expect(info.Size()).To(BeZero())
	})
})
