package opentelemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	clolog "github.com/ViaQ/logerr/v2/log/static"
	framework "github.com/openshift/cluster-logging-operator/test/framework/e2e"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// Namespace is where the Red Hat build of the OpenTelemetry operator is
	// installed
	Namespace = "openshift-opentelemetry-operator"

	// controllerManagerDeployment is the operator's controller deployment
	controllerManagerDeployment = "opentelemetry-operator-controller-manager"

	// packageName is the Red Hat build of the OpenTelemetry operator package
	// in the redhat-operators catalog
	packageName = "opentelemetry-product"

	// channel is the catalog channel to subscribe to
	channel = "stable"

	retryInterval = 1 * time.Second
	timeout       = 5 * time.Minute

	// the collection endpoints: the objects are created by POST, their
	// names carried by the request bodies
	operatorGroupURI     = "apis/operators.coreos.com/v1/namespaces/%s/operatorgroups"
	operatorGroupListURI = "apis/operators.coreos.com/v1/namespaces/%s/operatorgroups"
	subscriptionURI      = "apis/operators.coreos.com/v1alpha1/namespaces/%s/subscriptions"

	operatorGroupYaml = `
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: opentelemetry-operator-group
  namespace: openshift-opentelemetry-operator
spec:
  targetNamespaces: [ ]
  upgradeStrategy: Default
`
	subscriptionYaml = `
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: opentelemetry-product
  namespace: openshift-opentelemetry-operator
spec:
  channel: stable
  name: opentelemetry-product
  source: redhat-operators
  sourceNamespace: openshift-marketplace
  installPlanApproval: Automatic
`
)

// Deploy installs the Red Hat build of the OpenTelemetry operator, or skips
// the install when it is already deployed. Only install when the operator
// deployment is confirmed absent: reinstalling would register cleanups that
// delete an operator we did not create, so an existing deployment (e.g.
// pre-installed on the cluster or left over from a prior run) is handled
// without entering the install path
func Deploy(f *framework.E2ETestFramework) error {
	dep, err := f.KubeClient.AppsV1().Deployments(Namespace).Get(context.TODO(), controllerManagerDeployment, metav1.GetOptions{})
	switch {
	case err == nil:
		if dep.Spec.Replicas != nil && dep.Status.AvailableReplicas == *dep.Spec.Replicas {
			clolog.V(1).Info("opentelemetry operator already available; skipping install",
				"namespace", Namespace, "deployment", controllerManagerDeployment)
			return nil
		}
		// Deployment exists but is not yet fully available; wait for it rather
		// than attempting a second install.
		clolog.V(1).Info("opentelemetry operator deployment exists but not yet available; waiting",
			"namespace", Namespace, "deployment", controllerManagerDeployment)
		return f.WaitForDeployment(Namespace, controllerManagerDeployment, retryInterval, timeout)
	case !apierrors.IsNotFound(err):
		// Unexpected error looking up the deployment; do not guess that it is absent.
		return err
	}

	clolog.V(1).Info("deploying opentelemetry operator", "namespace", Namespace, "package", packageName, "channel", channel)

	// Create the namespace directly rather than through CreateNamespace:
	// that helper substitutes the GENERATOR_NS environment variable, which
	// would install the operator outside the fixed namespace the protected
	// service account admission policy admits and the deployment wait
	// expects. An existing namespace is never recreated: it may carry an
	// in-flight installation (a subscription whose deployment has not
	// appeared yet), and only a namespace this run created is deleted by
	// the cleanup
	if _, err := f.KubeClient.CoreV1().Namespaces().Create(context.TODO(),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: Namespace}},
		metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		clolog.V(1).Info("opentelemetry operator namespace already exists", "namespace", Namespace)
	} else {
		f.AddCleanup(func() error {
			return f.KubeClient.CoreV1().Namespaces().Delete(context.TODO(), Namespace, metav1.DeleteOptions{})
		})
	}

	// Reuse an existing operator group when the namespace has one: a
	// namespace permits a single operator group, and the manifests may have
	// been applied first under a different name. Create one only when none
	// exists
	ogListURI := fmt.Sprintf(operatorGroupListURI, Namespace)
	ogList, err := f.Client().RESTClient().Get().RequestURI(ogListURI).Do(context.TODO()).Raw()
	if err != nil {
		return err
	}
	var existingOperatorGroups struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		} `json:"items"`
	}
	if err = json.Unmarshal(ogList, &existingOperatorGroups); err != nil {
		return err
	}
	if len(existingOperatorGroups.Items) == 0 {
		ogUri := fmt.Sprintf(operatorGroupURI, Namespace)
		if err = f.Client().RESTClient().Post().
			RequestURI(ogUri).
			SetHeader("Content-Type", "application/yaml").
			Body([]byte(operatorGroupYaml)).
			Do(context.TODO()).Error(); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
	} else {
		clolog.V(1).Info("opentelemetry operator namespace already has an operator group; reusing it",
			"namespace", Namespace, "operatorGroup", existingOperatorGroups.Items[0].Metadata.Name)
	}

	// Create the subscription: an existing one means an installation is
	// already in progress even though its deployment has not appeared yet,
	// so wait for that installation instead of wiping it
	subUri := fmt.Sprintf(subscriptionURI, Namespace)
	if err = f.Client().RESTClient().Post().
		RequestURI(subUri).
		SetHeader("Content-Type", "application/yaml").
		Body([]byte(subscriptionYaml)).
		Do(context.TODO()).Error(); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		clolog.V(1).Info("opentelemetry operator subscription already exists; waiting for its deployment",
			"namespace", Namespace, "subscription", packageName)
	}

	return f.WaitForDeployment(Namespace, controllerManagerDeployment, retryInterval, timeout)
}
