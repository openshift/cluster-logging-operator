package common

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
)

var _ = Describe("OtelConfigMapVolumeName", func() {
	DescribeTable("replicates the OpenTelemetry operator's naming.ConfigMapExtra",
		func(name, expected string) {
			Expect(OtelConfigMapVolumeName(name)).To(Equal(expected))
		},
		// a plain DNS name passes through with the configmap- prefix
		Entry("plain name", "my-config", "configmap-my-config"),
		// the canonical case from the e2e deployment: dots become dashes
		Entry("dots become dashes", "openshift-service-ca.crt", "configmap-openshift-service-ca-crt"),
		// uppercase is lowered
		Entry("upper case is lowered", "My-Config", "configmap-my-config"),
		// non-alphanumeric characters in the middle of the name become dashes
		Entry("inner special characters become dashes", "my.config_map", "configmap-my-config-map"),
		// non-alphanumeric characters become dashes mid-name; the
		// configmap- prefix shields a name's leading edge, so only a
		// trailing special character can land on the final edge, where it
		// becomes 'a'
		Entry("leading special character in the name lands mid-name", "_config", "configmap--config"),
		Entry("trailing special character becomes a", "config_", "configmap-configa"),
		Entry("inner and trailing special characters", ".c.", "configmap--ca"),
		// the prefixed name is truncated to 63 characters
		Entry("long names are truncated to 63 characters",
			"0123456789012345678901234567890123456789012345678901234567890123456789",
			"configmap-01234567890123456789012345678901234567890123456789012",
		),
		// truncation that lands on a special character still sanitizes the
		// truncated edge: the 63rd character is the name's '.', which
		// becomes 'a'
		Entry("truncation landing on a special character sanitizes the edge",
			"0123456789012345678901234567890123456789012345678901.xyz",
			"configmap-0123456789012345678901234567890123456789012345678901a",
		),
	)

	DescribeTable("OtelConfigMapPath mounts entries under the sanitized volume name",
		func(name, file, expected string) {
			Expect(OtelConfigMapPath(name, file)).To(Equal(expected))
		},
		Entry("plain name", "my-config", "ca.crt", "/var/conf/configmap-my-config/ca.crt"),
		Entry("dotted name", "openshift-service-ca.crt", "service-ca.crt",
			"/var/conf/configmap-openshift-service-ca-crt/service-ca.crt"),
	)
})

var _ = Describe("LogSourceVolumes", func() {
	DescribeTable("maps inputs to the node log source directories",
		func(inputs []obs.InputSpec, expected []SourceVolume) {
			Expect(LogSourceVolumes(inputs)).To(Equal(expected))
		},
		Entry("no inputs", nil, []SourceVolume{}),
		Entry("application input mounts the container logs",
			[]obs.InputSpec{{Type: obs.InputTypeApplication}},
			[]SourceVolume{{Name: SourcePodsName, Path: SourcePodsPath}},
		),
		Entry("infrastructure input mounts the container logs and journal",
			[]obs.InputSpec{{Type: obs.InputTypeInfrastructure, Infrastructure: &obs.Infrastructure{}}},
			[]SourceVolume{
				{Name: SourcePodsName, Path: SourcePodsPath},
				{Name: SourceJournalName, Path: SourceJournalPath},
			},
		),
		Entry("audit input mounts every audit directory",
			[]obs.InputSpec{{Type: obs.InputTypeAudit, Audit: &obs.Audit{}}},
			[]SourceVolume{
				{Name: SourceAuditdName, Path: SourceAuditdPath},
				{Name: SourceKubeAPIServerName, Path: SourceKubeAPIServerPath},
				{Name: SourceOpenshiftAPIServerName, Path: SourceOpenshiftAPIServerPath},
				{Name: SourceOAuthServerName, Path: SourceOAuthServerPath},
				{Name: SourceOAuthAPIServerName, Path: SourceOAuthAPIServerPath},
				{Name: SourceOVNName, Path: SourceOVNPath},
			},
		),
	)
})
