package observability

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/openshift/cluster-logging-operator/internal/collector/aws"

	log "github.com/ViaQ/logerr/v2/log/static"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	internalcontext "github.com/openshift/cluster-logging-operator/internal/api/context"
	internalobs "github.com/openshift/cluster-logging-operator/internal/api/observability"
	"github.com/openshift/cluster-logging-operator/internal/auth"
	"github.com/openshift/cluster-logging-operator/internal/collector"
	"github.com/openshift/cluster-logging-operator/internal/collector/otelc"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/factory"
	forwardergenerator "github.com/openshift/cluster-logging-operator/internal/generator/forwarder"
	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	generatorhelpers "github.com/openshift/cluster-logging-operator/internal/generator/helpers"
	"github.com/openshift/cluster-logging-operator/internal/metrics"
	"github.com/openshift/cluster-logging-operator/internal/network"
	"github.com/openshift/cluster-logging-operator/internal/reconcile"
	"github.com/openshift/cluster-logging-operator/internal/runtime/serviceaccount"
	"github.com/openshift/cluster-logging-operator/internal/tls"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ReconcileCollector generates and deploys all resources required by the ClusterLogForwarder
func ReconcileCollector(context internalcontext.ForwarderContext, pollInterval, timeout time.Duration) (err error) {

	if err = reconcile.SecurityContextConstraints(context.Client, context.Reader, auth.NewSCC()); err != nil {
		log.V(3).Error(err, "reconcile.SecurityContextConstraints")
		return err
	}

	ownerRef := utils.AsOwner(context.Forwarder)
	resourceNames := factory.ResourceNames(*context.Forwarder)

	options := framework.Options{}

	// Set options to any options added during initialization of CLF
	if context.AdditionalContext != nil {
		options = context.AdditionalContext
	}

	if internalobs.Outputs(context.Forwarder.Spec.Outputs).NeedServiceAccountToken() {
		// temporarily create SA token until collector is capable of dynamically reloading a projected serviceaccount token
		var sa *corev1.ServiceAccount
		sa, err = serviceaccount.Get(context.Client, context.Forwarder.Namespace, context.Forwarder.Spec.ServiceAccount.Name)
		if err != nil {
			log.V(3).Error(err, "serviceaccount.Get")
			return err
		}
		var saTokenSecret *corev1.Secret
		if saTokenSecret, err = auth.ReconcileServiceAccountTokenSecret(sa, context.Client, context.Forwarder.Namespace, resourceNames.ServiceAccountTokenSecret, ownerRef); err != nil {
			log.V(3).Error(err, "auth.ReconcileServiceAccountTokenSecret")
			return err
		}
		context.Secrets[saTokenSecret.Name] = saTokenSecret
		options[framework.OptionServiceAccountTokenSecretName] = resourceNames.ServiceAccountTokenSecret
	}

	// Add roles to ServiceAccount to allow the collector to read from the node
	if err = auth.ReconcileRBAC(context.Client, context.Forwarder.Name, context.Forwarder.Namespace, context.Forwarder.Spec.ServiceAccount.Name, ownerRef); err != nil {
		log.V(3).Error(err, "auth.ReconcileRBAC")
		return
	}

	// Add ClusterRoleBinding to allow the collector to validate bearer tokens for metrics endpoint
	if err = auth.ReconcileMetricsAuthRBAC(context.Client, resourceNames.MetricsAuthClusterRoleBinding, context.Forwarder.Namespace, context.Forwarder.Spec.ServiceAccount.Name); err != nil {
		log.V(3).Error(err, "auth.ReconcileMetricsAuthRBAC")
		return
	}

	// TODO: This can be the same per NS but what is the ownerref?  Multiple CLFs will clash
	if err = collector.ReconcileTrustedCABundleConfigMap(context.Client, context.Forwarder.Namespace, resourceNames.CaTrustBundle, ownerRef); err != nil {
		log.Error(err, "collector.ReconcileTrustedCABundleConfigMap")
		return err
	}
	trustedCABundle := collector.WaitForTrustedCAToBePopulated(context.Client, context.Forwarder.Namespace, resourceNames.CaTrustBundle, pollInterval, timeout)

	if aws.RequiresProfilesConfigMap(context.Forwarder.Spec.Outputs) {
		awsCredsFile, err := aws.ReconcileCredsFile(context.Client, context.Reader, context.Forwarder.Namespace, resourceNames.AwsCredentialsFile, context.Forwarder.Name, context.Forwarder.Spec.Outputs, context.Secrets, context.ConfigMaps, ownerRef)
		if err != nil {
			log.V(3).Error(err, "collector.ReconcileAWSProfileConfig")
			return err
		}
		if awsCredsFile != nil {
			context.ConfigMaps[awsCredsFile.Name] = awsCredsFile
		}
	}

	var collectorConfig string
	if collectorConfig, err = GenerateConfig(context.Client, *context.Forwarder, *resourceNames, context.Secrets, options); err != nil {
		log.V(9).Error(err, "collector.GenerateConfig")
		return err
	}
	log.V(3).Info("Generated collector config", "config", collectorConfig)

	var collectorConfHash string
	collectorConfHash, err = utils.CalculateMD5Hash(collectorConfig)
	if err != nil {
		log.Error(err, "unable to calculate MD5 hash")
		return
	}

	isDaemonSet := !internalobs.DeployAsDeployment(*context.Forwarder)
	log.V(3).Info("Deploying as DaemonSet", "isDaemonSet", isDaemonSet)
	collectorFactory := collector.New(
		collectorConfHash,
		context.ClusterID,
		context.Forwarder.Spec.Collector,
		context.Secrets, context.ConfigMaps,
		context.Forwarder.Spec,
		resourceNames,
		isDaemonSet,
		context.Forwarder.Annotations,
	)

	// The OpenTelemetry operator owns the workload lifecycle of an otelc
	// based collector: create the OpenTelemetryCollector CR derived from the
	// collector factory's pod spec instead of deploying the collector
	// directly
	if internalobs.IsOtelc(*context.Forwarder) {
		// Gracefully fail when the OpenTelemetryCollector custom resource
		// definition is not served (the OpenTelemetry operator is not
		// installed): record it on the forwarder's status and return early
		// without attempting to deploy anything. Other request failures are
		// not a missing operator: propagate them without changing the
		// forwarder's validity
		if err := otelc.CRDAvailable(context.Client); err != nil {
			if !errors.Is(err, otelc.ErrCRDNotServed) {
				return err
			}
			message := "the OpenTelemetry collector requires the OpenTelemetry operator, which does not appear to be installed: " + err.Error()
			internalobs.SetCondition(&context.Forwarder.Status.Conditions, internalobs.NewCondition(
				obs.ConditionTypeValid, metav1.ConditionFalse, obs.ReasonOpenTelemetryOperatorMissing, message))
			log.Error(err, "the OpenTelemetryCollector resource is not served; the OpenTelemetry operator is required for an otelc collector")
			return errors.New(message)
		}

		tlsProfile, _ := tls.FetchAPIServerTlsProfile(context.Client)
		desired, err := otelc.NewOpenTelemetryCollector(
			collectorFactory,
			*context.Forwarder,
			resourceNames.CommonName,
			collectorConfig,
			context.ClusterID,
			trustedCABundle,
			tls.GetClusterTLSProfileSpec(tlsProfile),
			ownerRef)
		if err != nil {
			log.Error(err, "otelc.NewOpenTelemetryCollector")
			return err
		}
		if err := reconcile.OpenTelemetryCollector(context.Client, desired); err != nil {
			log.Error(err, "reconcile.OpenTelemetryCollector")
			return err
		}
		return nil
	}

	if err = collectorFactory.ReconcileCollectorConfig(context.Client, context.Reader, context.Forwarder.Namespace, collectorConfig, ownerRef); err != nil {
		log.Error(err, "collector.ReconcileCollectorConfig")
		return
	}

	reconcileWorkload := collectorFactory.ReconcileDaemonset
	if !isDaemonSet {
		reconcileWorkload = collectorFactory.ReconcileDeployment
	}

	if err := reconcileWorkload(context.Client, context.Forwarder.Namespace, trustedCABundle, ownerRef); err != nil {
		log.Error(err, "Error reconciling the deployment of the collector")
		return err
	}

	if err := collectorFactory.ReconcileInputServices(context.Client, context.Reader, context.Forwarder.Namespace, ownerRef, collectorFactory.CommonLabelInitializer); err != nil {
		log.Error(err, "collector.ReconcileInputServices")
		return err
	}
	networkPolicyName := fmt.Sprintf("%s-%s", constants.CollectorName, resourceNames.CommonName)
	// Reconcile NetworkPolicy for the collector daemonset
	if context.Forwarder.Spec.Collector != nil && context.Forwarder.Spec.Collector.NetworkPolicy != nil {
		if err := network.ReconcileClusterLogForwarderNetworkPolicy(context.Client, context.Forwarder.Namespace, networkPolicyName, context.Forwarder.Name, constants.CollectorName, context.Forwarder.Spec.Collector.NetworkPolicy.RuleSet, context.Forwarder.Spec.Outputs, context.Forwarder.Spec.Inputs, ownerRef, collectorFactory.CommonLabelInitializer); err != nil {
			log.Error(err, "collector.ReconcileNetworkPolicy")
			return err
		}
	} else {
		// If no NetworkPolicy spec is defined, attempt to remove any existing NetworkPolicy
		if err := network.RemoveNetworkPolicy(context.Client, context.Forwarder.Namespace, networkPolicyName); err != nil {
			log.Error(err, "collector.RemoveNetworkPolicy")
			return err
		}
	}

	// Reconcile resources to support metrics gathering
	if err := network.ReconcileService(context.Client, context.Forwarder.Namespace, resourceNames.CommonName, context.Forwarder.Name, constants.CollectorName, constants.MetricsPortName, resourceNames.SecretMetrics, constants.MetricsPort, ownerRef, collectorFactory.CommonLabelInitializer); err != nil {
		log.Error(err, "collector.ReconcileService")
		return err
	}
	metricsSelector := metrics.BuildSelector(constants.CollectorName, resourceNames.CommonName)
	if err := metrics.ReconcileServiceMonitor(context.Client, context.Forwarder.Namespace, resourceNames.CommonName, resourceNames.CommonName, ownerRef, metricsSelector, constants.MetricsPortName, metrics.FullRelabelConfigs, constants.MetricsCollectionProfileFull); err != nil {
		log.Error(err, "collector.ReconcileServiceMonitor full")
		return err
	}
	if err := metrics.ReconcileServiceMonitor(context.Client, context.Forwarder.Namespace, constants.MetricsCollectionProfileMinimal+"-"+resourceNames.CommonName, resourceNames.CommonName, ownerRef, metricsSelector, constants.MetricsPortName, metrics.CollectorMinimalRelabelConfigs, constants.MetricsCollectionProfileMinimal); err != nil {
		log.Error(err, "collector.ReconcileServiceMonitor minimal")
		return err
	}
	if err := metrics.ReconcileServiceMonitor(context.Client, context.Forwarder.Namespace, constants.MetricsCollectionProfileTelemetry+"-"+resourceNames.CommonName, resourceNames.CommonName, ownerRef, metricsSelector, constants.MetricsPortName, metrics.CollectorTelemetryRelabelConfigs, constants.MetricsCollectionProfileTelemetry); err != nil {
		log.Error(err, "collector.ReconcileServiceMonitor telemetry")
		return err
	}

	return nil
}

func GenerateConfig(k8Client client.Client, clf obs.ClusterLogForwarder, resourceNames factory.ForwarderResourceNames, secrets internalobs.Secrets, op framework.Options) (config string, err error) {
	tlsProfile, _ := tls.FetchAPIServerTlsProfile(k8Client)
	op[framework.ClusterTLSProfileSpec] = tls.GetClusterTLSProfileSpec(tlsProfile)
	EvaluateAnnotationsForEnabledCapabilities(clf.Annotations, op)
	g := forwardergenerator.New(internalobs.CollectorImplementation(clf))
	generatedConfig, err := g.GenerateConf(secrets, clf.Spec, clf.Namespace, clf.Name, resourceNames, op)

	if err != nil {
		log.Error(err, "Unable to generate log configuration")
		return "", err
	}

	log.V(3).Info("ClusterLogForwarder generated config", generatedConfig)
	return generatedConfig, err
}

// EvaluateAnnotationsForEnabledCapabilities populates generator options with capabilities enabled by the ClusterLogForwarder
func EvaluateAnnotationsForEnabledCapabilities(annotations map[string]string, options framework.Options) {
	if annotations == nil {
		return
	}
	for key, value := range annotations {
		switch key {
		case constants.AnnotationDebugOutput:
			if strings.ToLower(value) == "true" {
				options[generatorhelpers.EnableDebugOutput] = "true"
			}
		}
	}
}
