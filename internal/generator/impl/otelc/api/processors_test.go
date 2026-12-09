package api_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	api "github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	"gopkg.in/yaml.v3"
)

var _ = Describe("Processors unmarshaling", func() {

	It("decodes processors with their identity", func() {
		var decoded api.Processors
		Expect(yaml.Unmarshal([]byte(`
k8s_attributes:
  extract:
    metadata: [k8s.pod.name]
resource/labels:
  attributes:
    - key: openshift.label.foo
      value: bar
      action: upsert
`), &decoded)).To(Succeed())

		merged := api.Processors{}
		merged.Merge(decoded)
		merged.Merge(decoded)
		Expect(merged).To(HaveLen(2), "distinct identities must not collapse under an empty key")
		Expect(merged["k8s_attributes"].ID()).To(Equal("k8s_attributes"))
		Expect(merged["k8s_attributes"].ProcessorType()).To(Equal(types.ProcessorTypeK8sAttributes))
		Expect(merged["resource/labels"].ID()).To(Equal("resource/labels"))
		Expect(merged["resource/labels"].ProcessorType()).To(Equal(types.ProcessorTypeResource))
	})
})
