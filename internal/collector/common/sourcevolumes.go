package common

import (
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
)

// SourceVolume pairs the volume name with the node filesystem path holding a
// log source
type SourceVolume struct {
	Name string
	Path string
}

const (
	// SourcePodsName and SourcePodsPath hold the CRI-O container logs
	SourcePodsName = "varlogpods"
	SourcePodsPath = "/var/log/pods"

	// SourceJournalName and SourceJournalPath hold the node journald logs
	SourceJournalName = "varlogjournal"
	SourceJournalPath = "/var/log/journal"

	// SourceAuditdName and SourceAuditdPath hold the Linux auditd logs
	SourceAuditdName = "varlogaudit"
	SourceAuditdPath = "/var/log/audit"

	// SourceKubeAPIServerName and SourceKubeAPIServerPath hold the Kubernetes API audit logs
	SourceKubeAPIServerName = "varlogkubeapiserver"
	SourceKubeAPIServerPath = "/var/log/kube-apiserver"

	// SourceOpenshiftAPIServerName and SourceOpenshiftAPIServerPath hold the OpenShift API audit logs
	SourceOpenshiftAPIServerName = "varlogopenshiftapiserver"
	SourceOpenshiftAPIServerPath = "/var/log/openshift-apiserver"

	// SourceOAuthServerName and SourceOAuthServerPath hold the OAuth server logs
	SourceOAuthServerName = "varlogoauthserver"
	SourceOAuthServerPath = "/var/log/oauth-server"

	// SourceOAuthAPIServerName and SourceOAuthAPIServerPath hold the OAuth API server logs
	SourceOAuthAPIServerName = "varlogoauthapiserver"
	SourceOAuthAPIServerPath = "/var/log/oauth-apiserver"

	// SourceOVNName and SourceOVNPath hold the OVN audit logs
	SourceOVNName = "varlogovn"
	SourceOVNPath = "/var/log/ovn"
)

// LogSourceVolumes returns the node filesystem directories holding the log
// sources the given inputs read. It is the single source of truth shared by
// the CLO-managed vector daemonset and the OpenTelemetryCollector CR
// creation, so both collectors mount the same host directories for the same
// inputs
func LogSourceVolumes(inputs []obs.InputSpec) []SourceVolume {
	inputTypes := internalobs.Inputs(inputs)
	sources := []SourceVolume{}
	add := func(name, path string) {
		sources = append(sources, SourceVolume{Name: name, Path: path})
	}
	if inputTypes.HasContainerSource() {
		add(SourcePodsName, SourcePodsPath)
	}
	if inputTypes.HasJournalSource() {
		add(SourceJournalName, SourceJournalPath)
	}
	if inputTypes.HasAuditSource(obs.AuditSourceAuditd) {
		add(SourceAuditdName, SourceAuditdPath)
	}
	if inputTypes.HasAuditSource(obs.AuditSourceKube) {
		add(SourceKubeAPIServerName, SourceKubeAPIServerPath)
	}
	if inputTypes.HasAuditSource(obs.AuditSourceOpenShift) {
		add(SourceOpenshiftAPIServerName, SourceOpenshiftAPIServerPath)
		add(SourceOAuthServerName, SourceOAuthServerPath)
		add(SourceOAuthAPIServerName, SourceOAuthAPIServerPath)
	}
	if inputTypes.HasAuditSource(obs.AuditSourceOVN) {
		add(SourceOVNName, SourceOVNPath)
	}
	return sources
}
