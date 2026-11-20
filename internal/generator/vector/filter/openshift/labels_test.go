package openshift_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/openshift/cluster-logging-operator/internal/generator/vector/filter/openshift"
)

var _ = Describe("", func() {
	It("should return no filter when the label set is nil", func() {
		Expect(openshift.NewLabelsFilter(nil).VRL()).To(BeEmpty())
	})
	It("should return no filter when the label set is empty", func() {
		Expect(openshift.NewLabelsFilter(map[string]string{}).VRL()).To(BeEmpty())
	})
	It("should return a filter with that will set the desired labels", func() {
		Expect(openshift.NewLabelsFilter(map[string]string{
			"foo": "bar",
			"xyz": "abc",
		}).VRL()).To(Equal(`._internal.openshift.labels = .openshift.labels = {"foo":"bar","xyz":"abc"}`))
	})
	It("should render label values containing HTML characters literally", func() {
		// JSON's default HTML escaping produces unicode escapes that are invalid VRL.
		vrl, err := openshift.NewLabelsFilter(map[string]string{"env": "a&b<c>"}).VRL()
		Expect(err).NotTo(HaveOccurred())
		Expect(vrl).To(Equal(`._internal.openshift.labels = .openshift.labels = {"env":"a&b<c>"}`))
	})
	It("should escape interpolation markers in label values", func() {
		// VRL evaluates {{..}} inside double-quoted strings; label data must stay literal.
		vrl, err := openshift.NewLabelsFilter(map[string]string{"env": "a{{x}}b"}).VRL()
		Expect(err).NotTo(HaveOccurred())
		Expect(vrl).To(Equal(`._internal.openshift.labels = .openshift.labels = {"env":"a\{{x}}b"}`))
	})
})
