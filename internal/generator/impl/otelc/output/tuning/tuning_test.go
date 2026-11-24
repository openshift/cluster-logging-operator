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
		maxRetry := 90 * time.Second
		tuning.Apply(exporter, &obs.BaseOutputTuningSpec{
			MinRetryDuration: &minRetry,
			MaxRetryDuration: &maxRetry,
		})

		Expect(exporter.RetryOnFailure).ToNot(BeNil())
		Expect(exporter.RetryOnFailure.Enabled).To(BeTrue())
		Expect(exporter.RetryOnFailure.InitialInterval).To(Equal("2s"))
		Expect(exporter.RetryOnFailure.MaxInterval).To(Equal("1m30s"))
	})

	It("preserves existing retry settings it does not override", func() {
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
		Expect(exporter.RetryOnFailure.MaxElapsedTime).To(Equal("10m"))
	})

	It("leaves the exporter unchanged without retry tuning", func() {
		exporter := exporters.NewOtlpHttp("test", "https://localhost:4318")

		tuning.Apply(exporter, &obs.BaseOutputTuningSpec{})
		Expect(exporter.RetryOnFailure).To(BeNil())

		tuning.Apply(exporter, nil)
		Expect(exporter.RetryOnFailure).To(BeNil())
	})
})
