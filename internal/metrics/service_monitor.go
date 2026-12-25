package metrics

import (
	"fmt"

	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/internal/reconcile"
	"github.com/openshift/cluster-logging-operator/internal/runtime"
	"github.com/openshift/cluster-logging-operator/internal/utils"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	prometheusCAFile          = "/etc/prometheus/configmaps/serving-certs-ca-bundle/service-ca.crt"
	prometheusBearerTokenFile = "/var/run/secrets/kubernetes.io/serviceaccount/token"
)

// jobLabelKey returns the Service label key used by the ServiceMonitor with the
// given name to derive the `job` label of its targets.
func jobLabelKey(name string) string {
	return fmt.Sprintf("monitor-%s", name)
}

// ServiceJobLabels returns the labels that must be set on the metrics Service
// named `name` so that every ServiceMonitor generated for it can resolve its
// `jobLabel`. Prometheus copies the value of the jobLabel key from the target's
// Service labels into the target's `job` label. When the key is absent, the
// profiles fall back to the same `job` label and their scrape streams collide,
// producing out-of-order samples. The value is the ServiceMonitor name, so each
// collection profile gets a distinct `job` label.
func ServiceJobLabels(name string) map[string]string {
	smNames := []string{
		name,
		constants.MetricsCollectionProfileMinimal + "-" + name,
		constants.MetricsCollectionProfileTelemetry + "-" + name,
	}
	labels := make(map[string]string, len(smNames))
	for _, smName := range smNames {
		labels[jobLabelKey(smName)] = smName
	}
	return labels
}

func newServiceMonitor(namespace, name, serviceName string, owner metav1.OwnerReference, selector map[string]string, portName string, metricRelabelConfigs []*monitoringv1.RelabelConfig, profile string) *monitoringv1.ServiceMonitor {
	var endpoint = []monitoringv1.Endpoint{
		{
			Port:            portName,
			Path:            "/metrics",
			Scheme:          "https",
			BearerTokenFile: prometheusBearerTokenFile,
			TLSConfig: &monitoringv1.TLSConfig{
				CAFile: prometheusCAFile,
				SafeTLSConfig: monitoringv1.SafeTLSConfig{
					ServerName: fmt.Sprintf("%s.%s.svc", serviceName, namespace),
				},
			},
			MetricRelabelConfigs: metricRelabelConfigs,
		},
	}

	desired := runtime.NewServiceMonitor(namespace, name)
	if desired.Labels == nil {
		desired.Labels = map[string]string{}
	}
	desired.Labels[constants.LabelMetricsCollectionProfile] = profile
	desired.Spec = monitoringv1.ServiceMonitorSpec{
		JobLabel:  jobLabelKey(name),
		Endpoints: endpoint,
		Selector: metav1.LabelSelector{
			MatchLabels: selector,
		},
		NamespaceSelector: monitoringv1.NamespaceSelector{
			MatchNames: []string{namespace},
		},
		PodTargetLabels: []string{
			constants.LabelK8sName,
			constants.LabelK8sComponent,
			constants.LabelK8sPartOf,
			constants.LabelK8sInstance,
		},
	}

	utils.AddOwnerRefToObject(desired, owner)

	return desired
}

func BuildSelector(component, instance string) map[string]string {
	return map[string]string{
		constants.LabelLoggingServiceType: constants.ServiceTypeMetrics,
		constants.LabelK8sComponent:       component,
		constants.LabelK8sInstance:        instance,
	}
}

func ReconcileServiceMonitor(k8sClient client.Client, namespace, name, serviceName string, owner metav1.OwnerReference, selector map[string]string, portName string, metricRelabelConfigs []*monitoringv1.RelabelConfig, profile string) error {
	desired := newServiceMonitor(namespace, name, serviceName, owner, selector, portName, metricRelabelConfigs, profile)
	return reconcile.ServiceMonitor(k8sClient, desired)
}
