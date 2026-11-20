package helpers

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("MarshalVRL", func() {
	DescribeTable("renders values as JSON usable in VRL string literals",
		func(v any, expected string) {
			s, err := MarshalVRL(v)
			Expect(err).NotTo(HaveOccurred())
			Expect(s).To(Equal(expected))
		},
		Entry("plain string", "abc", `"abc"`),
		Entry("double quote is escaped", `a"b`, `"a\"b"`),
		Entry("backslash is escaped", `a\b`, `"a\\b"`),
		Entry("newline is escaped", "a\nb", `"a\nb"`),
		// HTML characters must render literally: JSON's <-style escapes are invalid VRL.
		Entry("HTML characters are not escaped", `a&b<c>`, `"a&b<c>"`),
		// Control characters use VRL's brace form, not JSON's \uXXXX.
		Entry("control character uses brace form", "a\x01b", `"a\u{0001}b"`),
		// VRL evaluates {{..}} inside double-quoted strings; data values must stay literal.
		Entry("interpolation markers are escaped", "a{{x}}b", `"a\{{x}}b"`),
		Entry("lone braces are untouched", "a{b}c", `"a{b}c"`),
		Entry("slice of strings", []string{"get", "list"}, `["get","list"]`),
	)
})
