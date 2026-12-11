package tuning_test

import (
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/exporters"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/output/tuning"
)

func TestTuning(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Output Tuning Suite")
}

var _ = Describe("Apply", func() {
	It("maps the retry duration tuning to the retry backoff intervals", func() {
		exporter := exporters.NewOtlpHttp("test", "https://localhost:4318")

		minRetry := 2 * time.Second
		// above the collector's 5m max_elapsed_time default: the unlimited
		// retry policy keeps the generated config valid for the collector's
		// validation (max_elapsed_time must not be less than the intervals)
		maxRetry := 10 * time.Minute
		tuning.Apply(exporter, &obs.BaseOutputTuningSpec{
			MinRetryDuration: &minRetry,
			MaxRetryDuration: &maxRetry,
		})

		Expect(exporter.RetryOnFailure).ToNot(BeNil())
		Expect(exporter.RetryOnFailure.Enabled).To(BeTrue())
		Expect(exporter.RetryOnFailure.InitialInterval).To(Equal("2s"))
		Expect(exporter.RetryOnFailure.MaxInterval).To(Equal("10m0s"))
		Expect(exporter.RetryOnFailure.MaxElapsedTime).To(Equal("0"))
	})

	It("applies the unlimited retry policy over existing retry settings", func() {
		exporter := exporters.NewOtlpHttp("test", "https://localhost:4318")
		exporter.RetryOnFailure = &types.RetrySettings{
			Enabled:        true,
			MaxElapsedTime: "10m",
		}

		minRetry := 1 * time.Second
		tuning.Apply(exporter, &obs.BaseOutputTuningSpec{
			MinRetryDuration: &minRetry,
		})

		Expect(exporter.RetryOnFailure.InitialInterval).To(Equal("1s"))
		// vector, the parity baseline, retries indefinitely: the total retry
		// time budget is not a policy the tuning maps
		Expect(exporter.RetryOnFailure.MaxElapsedTime).To(Equal("0"))
	})

	It("leaves the exporter unchanged without retry tuning", func() {
		exporter := exporters.NewOtlpHttp("test", "https://localhost:4318")

		tuning.Apply(exporter, &obs.BaseOutputTuningSpec{})
		Expect(exporter.RetryOnFailure).To(BeNil())

		tuning.Apply(exporter, nil)
		Expect(exporter.RetryOnFailure).To(BeNil())
	})
})
