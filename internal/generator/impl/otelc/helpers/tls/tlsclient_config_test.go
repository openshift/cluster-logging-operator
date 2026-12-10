package tls

import (
	"crypto/tls"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/openshift/cluster-logging-operator/internal/generator/framework"
	"github.com/openshift/cluster-logging-operator/internal/generator/impl/otelc/api/types"
	tlsprofile "github.com/openshift/cluster-logging-operator/internal/tls"
	"github.com/openshift/cluster-logging-operator/internal/utils"
)

func TestTlsClientConfig(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Otelc TLS Client Config Suite")
}

var _ = Describe("SetTLSProfile", func() {

	It("converts the resolved OpenSSL cipher names to the collector's suite form", func() {
		op := utils.Options{}
		framework.SetTLSProfileOptionsFrom(op, nil)
		Expect(op).To(HaveKey(framework.Ciphers))

		config := SetTLSProfile(&types.TlsClientConfig{}, op)

		Expect(config.CipherSuites).ToNot(BeEmpty())
		// the collector accepts the Go crypto/tls CipherSuite.Name
		// values: every converted TLS 1.2 suite names a real suite, and
		// every mapped OpenShift profile suite got converted
		known := map[string]bool{}
		for _, suite := range tls.CipherSuites() {
			known[suite.Name] = true
		}
		// TLS 1.3 suites are not listed by tls.CipherSuites()
		tls13 := map[string]bool{
			"TLS_AES_128_GCM_SHA256":       true,
			"TLS_AES_256_GCM_SHA384":       true,
			"TLS_CHACHA20_POLY1305_SHA256": true,
		}
		for _, suite := range config.CipherSuites {
			Expect(known[suite] || tls13[suite]).To(BeTrue(), "cipher suite %q must be a crypto/tls suite name", suite)
			Expect(strings.HasPrefix(suite, "ECDHE-")).To(BeFalse(), "OpenSSL-named suite %q was not converted", suite)
		}
		Expect(config.MinVersion).To(Equal("1.2"),
			"the minimum version is converted to the collector's form")
	})

	It("leaves unmapped names unchanged, including TLS 1.3 suites", func() {
		Expect(tlsprofile.OpenSSLToIANAName("TLS_CHACHA20_POLY1305_SHA256")).To(Equal("TLS_CHACHA20_POLY1305_SHA256"))
		Expect(tlsprofile.OpenSSLToIANAName("ECDHE-RSA-CHACHA20-POLY1305")).To(Equal("TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256"))
		Expect(tlsprofile.OpenSSLToIANAName("something-unmapped")).To(Equal("something-unmapped"))
	})
})
