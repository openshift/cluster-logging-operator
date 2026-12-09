package otlp_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/exporters"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/output/otlp"
)

func TestOtlp(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "OTLP Output Suite")
}

var _ = Describe("otlp.New", func() {

	It("uses the configured custom path verbatim as the logs endpoint", func() {
		exportersMap, _ := otlp.New(obs.OutputSpec{
			Name: "my-otlp",
			Type: obs.OutputTypeOTLP,
			OTLP: &obs.OTLP{URL: "http://gateway:8080/custom/path"},
		}, nil)

		exporter := exportersMap["otlp_http/my-otlp"].(*exporters.OtlpHttp)
		// the complete URL is the logs endpoint: the exporter appends no
		// request path, so the custom path is honored
		Expect(exporter.LogsEndpoint).To(Equal("http://gateway:8080/custom/path"))
	})

	It("uses a URL ending in the OTLP-spec path unchanged", func() {
		exportersMap, _ := otlp.New(obs.OutputSpec{
			Name: "my-otlp",
			Type: obs.OutputTypeOTLP,
			OTLP: &obs.OTLP{URL: "http://gateway:4318/v1/logs"},
		}, nil)

		exporter := exportersMap["otlp_http/my-otlp"].(*exporters.OtlpHttp)
		Expect(exporter.LogsEndpoint).To(Equal("http://gateway:4318/v1/logs"))
	})

	It("returns no exporter without an OTLP spec", func() {
		exportersMap, exts := otlp.New(obs.OutputSpec{
			Name: "my-otlp",
			Type: obs.OutputTypeOTLP,
		}, nil)
		Expect(exportersMap).To(BeEmpty())
		Expect(exts).To(BeEmpty())
	})
})
