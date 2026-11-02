package constants

import (
	v1 "k8s.io/api/core/v1"
)

const (

	// TLS keys, used by any output that supports TLS.

	ClientCertKey      = "tls.crt"
	ClientPrivateKey   = "tls.key"
	TrustedCABundleKey = "ca-bundle.crt"
	Passphrase         = "passphrase"

	// Username/Password keys, used by any output with username/password authentication.

	ClientUsername = "username"
	ClientPassword = "password"

	// Output-specific keys

	SharedKey                   = "shared_key"            // fluent forward
	AwsSecretAccessKey          = "aws_secret_access_key" //nolint:gosec
	AwsAccessKeyID              = "aws_access_key_id"
	AwsRoleSessionName          = "cluster-logging" // identifier for role logging session
	AwsCredentialsConfigMapName = "aws-creds"
	AwsCredentialsKey           = "credentials" // credrequest key to check for sts-formatted secret
	AwsWebIdentityRoleKey       = "role_arn"    // manual key to check for sts-formatted secret

	SplunkHECTokenKey = `hecToken`

	TokenKey          = "token"
	LogCollectorToken = "logcollector-token"

	SingletonName = "instance"
	OpenshiftNS   = "openshift-logging"

	InjectTrustedCABundleLabel = "config.openshift.io/inject-trusted-cabundle"

	ComponentNameOtelc = "otelcol"

	//ServiceAccountSecretPath is the path to find the projected serviceAccount token and other SA secrets
	ServiceAccountSecretPath          = "/var/run/ocp-collector/serviceaccount"
	TrustedCABundleMountFile          = "tls-ca-bundle.pem"
	TrustedCABundleMountDir           = "/etc/pki/ca-trust/extracted/pem/"
	ElasticsearchName                 = "elasticsearch"
	VectorName                        = "vector"
	VectorReceiverName                = "vector-receiver"
	KibanaName                        = "kibana"
	LogfilesmetricexporterName        = "logfilesmetricexporter"
	LogfilesmetricexporterPort        = int32(2112)
	MetricsPortName                   = "metrics"
	MetricsPort                       = int32(24231)
	MetricsCollectionProfileFull      = "full"
	MetricsCollectionProfileMinimal   = "minimal"
	MetricsCollectionProfileTelemetry = "telemetry"
	PodSecurityLabelEnforce           = "pod-security.kubernetes.io/enforce"
	PodSecurityLabelValue             = "privileged"
	// Disable gosec linter, complains "possible hard-coded secret"
	CollectorSecretsDir         = "/var/run/ocp-collector/secrets" //nolint:gosec
	ConfigMapBaseDir            = "/var/run/ocp-collector/config"
	CollectorName               = "collector"
	CollectorConfigSecretName   = "collector-config"
	CollectorMetricSecretName   = "collector-metrics"
	CollectorServiceAccountName = "logcollector"
	CollectorTrustedCAName      = "collector-trusted-ca-bundle"

	VectorImageEnvVar         = "RELATED_IMAGE_VECTOR"
	OtelcImageEnvVar          = "RELATED_IMAGE_OTEL_COLLECTOR"
	VectorReceiverImageEnvVar = "IMAGE_VECTOR_RECEIVER"
	LogfilesmetricImageEnvVar = "RELATED_IMAGE_LOG_FILE_METRIC_EXPORTER"

	ContainerLogDir = "/var/log/containers"
	PodLogDir       = "/var/log/pods"

	// Annotation Names
	AnnotationServingCertSecretName = "service.beta.openshift.io/serving-cert-secret-name"

	ClusterLogging         = "cluster-logging"
	ClusterLoggingOperator = "cluster-logging-operator"

	OptimisticLockErrorMsg = "the object has been modified; please apply your changes to the latest version and try again"

	HTTPReceiverPort   = 8443
	HTTPFormat         = "kubeAPIAudit"
	SyslogReceiverPort = 10514

	DefaultHTTPPort  = int32(80)
	DefaultHTTPSPort = int32(443)

	VolumeNameTrustedCA = "trusted-ca"

	STDOUT = "stdout"
	STDERR = "stderr"

	// DefaultMaxMessageSize is the default max_merged_line_bytes, in bytes, applied to a
	// container input's kubernetes_logs source when MaxMessageSize is not configured.
	DefaultMaxMessageSize = 262144 // 256Ki

	// MaxMessageSizeLimit is the largest MaxMessageSize, in bytes, that a container input
	// tuning spec may configure. Values above this are rejected by validation.
	MaxMessageSizeLimit = 132120576 // 126Mi
)

var ExtraNoProxyList = []string{}

var ProxyEnvVars = []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"}

func DefaultTolerations() []v1.Toleration {
	return []v1.Toleration{
		{
			Key:      "node-role.kubernetes.io/master",
			Operator: v1.TolerationOpExists,
			Effect:   v1.TaintEffectNoSchedule,
		},
		{
			Key:      "node.kubernetes.io/disk-pressure",
			Operator: v1.TolerationOpExists,
			Effect:   v1.TaintEffectNoSchedule,
		},
	}
}
