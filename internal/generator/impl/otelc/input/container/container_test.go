package container_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/receivers/operators"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/input/container"
	utilsyaml "github.com/openshift/cluster-logging-operator/internal/utils/yaml"
)

var _ = Describe("Container Input Operators", func() {
	Context("NewOperators", func() {
		It("should create a complete operator pipeline", func() {
			ops := container.NewOperators(
				"cluster-123",
				"",
				"container",
				"application")

			// Verify we have all expected operators
			Expect(ops).To(HaveLen(16))

			// Verify operator IDs in order
			expectedIDs := []string{
				"parse_container",
				"extract_level_quoted",
				"extract_level_unquoted",
				"default_level",
				"parse_severity",
				"remove_logtag",
				"copy_namespace_compat",
				"copy_pod_name_compat",
				"copy_container_name_compat",
				"add_node_name",
				"add_cluster_uid",
				"add_log_source",
				"add_log_type",
				"add_log_type_compat",
				"add_log_source_compat",
				"add_cluster_id_compat",
			}

			for i, expectedID := range expectedIDs {
				Expect(ops[i].ID).To(Equal(expectedID), "Operator %d should have ID %s", i, expectedID)
			}
		})

		It("should marshal to YAML correctly", func() {
			ops := container.NewOperators("cluster-123",
				"",
				"container",
				"application")

			data, err := utilsyaml.Marshal(ops)
			Expect(err).To(BeNil())

			yamlStr := string(data)

			// Verify key components are present
			Expect(yamlStr).To(ContainSubstring("type: container"))
			Expect(yamlStr).To(ContainSubstring("format: crio"))
			Expect(yamlStr).To(ContainSubstring("type: remove"))
			Expect(yamlStr).To(ContainSubstring("type: copy"))
			Expect(yamlStr).To(ContainSubstring("type: add"))
			// the deprecated ViaQ compatibility names mirror the k8s.*
			// resource attributes the container parser derives
			Expect(yamlStr).To(ContainSubstring("k8s.namespace.name"))
			Expect(yamlStr).To(ContainSubstring("k8s.pod.name"))
			Expect(yamlStr).To(ContainSubstring("k8s.container.name"))
			Expect(yamlStr).To(ContainSubstring("kubernetes.namespace_name"))
			Expect(yamlStr).To(ContainSubstring("kubernetes.pod_name"))
			Expect(yamlStr).To(ContainSubstring("kubernetes.container_name"))
		})

		It("should configure the severity evaluation chain", func() {
			ops := container.NewOperators("cluster-123",
				"",
				"container",
				"application")

			byID := map[string]operators.Operator{}
			for _, op := range ops {
				byID[op.ID] = op
			}

			// the quoted extraction runs unconditionally and continues
			// quietly when the message has no level token
			quoted := byID["extract_level_quoted"]
			Expect(quoted.Type).To(Equal(operators.OperatorTypeRegexParser))
			Expect(quoted.Config).To(HaveKeyWithValue("parse_from", "body"))
			Expect(quoted.Config).To(HaveKeyWithValue("on_error", "send_quiet"))

			// the unquoted extraction and the default only run when the
			// level attribute is still unset
			unquoted := byID["extract_level_unquoted"]
			Expect(unquoted.Config).To(HaveKeyWithValue("if", "attributes.level == nil"))
			defaultLevel := byID["default_level"]
			Expect(defaultLevel.Type).To(Equal(operators.OperatorTypeAdd))
			Expect(defaultLevel.Config).To(HaveKeyWithValue("value", "default"))

			// the severity parser keeps the level field (the deprecated
			// attribute) and maps vector's extended vocabulary
			severity := byID["parse_severity"]
			Expect(severity.Type).To(Equal(operators.OperatorTypeSeverityParser))
			Expect(severity.Config).To(HaveKeyWithValue("parse_from", "attributes.level"))
			Expect(severity.Config).To(HaveKeyWithValue("drop_field", false))
			mapping := severity.Config["mapping"].(map[string]interface{})
			Expect(mapping).To(HaveKey("fatal"))
			Expect(mapping).To(HaveKey("error"))
			Expect(mapping).To(HaveKey("info"))
		})

		It("should configure the container parser for CRI-O with file path metadata", func() {
			ops := container.NewOperators("cluster-123",
				"",
				"container",
				"application")

			// First operator should be the container parser
			Expect(ops[0].Type).To(Equal(operators.OperatorTypeContainer))
			Expect(ops[0].ID).To(Equal("parse_container"))

			config := ops[0].Config
			Expect(config).To(HaveKeyWithValue("format", "crio"))
			// the k8s.* resource attributes are derived from the log file
			// path rather than parsed with a regex
			Expect(config).To(HaveKeyWithValue("add_metadata_from_filepath", true))
		})
	})

})
