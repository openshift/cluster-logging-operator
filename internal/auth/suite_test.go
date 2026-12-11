package auth_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/test"
	"k8s.io/client-go/kubernetes/scheme"
)

func TestAuth(t *testing.T) {
	test.Must(obs.AddToScheme(scheme.Scheme))
	RegisterFailHandler(Fail)
	RunSpecs(t, "[internal][auth] suite")
}
