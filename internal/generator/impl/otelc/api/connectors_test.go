package api

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	"gopkg.in/yaml.v3"
)

var _ = Describe("Connectors unmarshaling", func() {

	It("decodes connectors with their identity", func() {
		var connectors Connectors
		Expect(yaml.Unmarshal([]byte(`
routing/pipeline:
  error_mode: ignore
  table:
    - context: log
      condition: resource.attributes["openshift.log.type"] == "application"
      pipelines: [logs/pipeline_application]
routing:
  table:
    - context: log
      condition: resource.attributes["openshift.log.type"] == "audit"
      pipelines: [logs/pipeline_audit]
`), &connectors)).To(Succeed())

		Expect(connectors).To(HaveLen(2))
		Expect(connectors).To(HaveKey("routing/pipeline"))
		Expect(connectors).To(HaveKey("routing"))

		named := connectors["routing/pipeline"]
		Expect(named.ID()).To(Equal("routing/pipeline"))
		Expect(named.ConnectorType()).To(Equal(types.ConnectorTypeRouting))

		// the unnamed routing key decodes with the bare type as its identity
		unnamed := connectors["routing"]
		Expect(unnamed.ID()).To(Equal("routing"))
		Expect(unnamed.ConnectorType()).To(Equal(types.ConnectorTypeRouting))
	})

	It("merges decoded connectors without collapsing them", func() {
		var decoded Connectors
		Expect(yaml.Unmarshal([]byte(`
routing/one:
  table: []
routing/two:
  table: []
`), &decoded)).To(Succeed())

		merged := Connectors{}
		merged.Merge(decoded)
		merged.Merge(decoded)
		Expect(merged).To(HaveLen(2), "distinct identities must not collapse under an empty key")
		Expect(merged).To(HaveKey("routing/one"))
		Expect(merged).To(HaveKey("routing/two"))
	})
})
