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
		// encoding/json emits the \b and \f short forms for backspace and form
		// feed; VRL has no such escapes, so they must also become brace form.
		Entry("backspace uses brace form", "a\bb", `"a\u{0008}b"`),
		Entry("form feed uses brace form", "a\x0cb", `"a\u{000c}b"`),
		// A backslash in the data must not make the rewrite treat the text
		// following it as a JSON escape. Input: backslash + "u0041".
		Entry("data backslash-u sequence is untouched", "\x5c"+"u0041", `"\\u0041"`),
		Entry("data backslash before backspace", "a\\\x08b", `"a\\\u{0008}b"`),
		// VRL evaluates {{..}} inside double-quoted strings; data values must stay literal.
		Entry("interpolation markers are escaped", "a{{x}}b", `"a\{{x}}b"`),
		// VRL's template scanner consumes \}} as an escaped closing marker, so
		// a data backslash immediately before }} needs one extra backslash to
		// survive; a bare }} is safe because no template is ever opened.
		Entry("data backslash before closing markers is preserved", `a\}}b`, `"a\\\}}b"`),
		Entry("data backslash before opening markers is preserved", `a\{{b`, `"a\\\{{b"`),
		Entry("closing markers without a preceding backslash are untouched", `a}}b`, `"a}}b"`),
		Entry("data backslashes around template markers round-trip", `\{{x\}}`, `"\\\{{x\\\}}"`),
		Entry("lone braces are untouched", "a{b}c", `"a{b}c"`),
		Entry("slice of strings", []string{"get", "list"}, `["get","list"]`),
	)
})
