package apiaudit

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("wildcard matching", func() {
	DescribeTable("generates regexp from wildcard",
		func(wildcard, regexp string) {
			b := &strings.Builder{}
			wildcardRegexp(b, wildcard)
			Expect(regexp).To(Equal(b.String()))
		},
		Entry("", `abc`, `abc`),
		Entry("", `abc*`, `abc.*`),
		Entry("", `a*bc`, `a\*bc`),
		Entry("", `*abc`, `.*abc`),
		Entry("", `*abc*`, `.*abc.*`),
		Entry("", `*`, `.*`))

	DescribeTable("generates a VRL raw string literal with a regexp matching the wildcards",
		func(wildcards []string, expected string, match, nomatch []string) {
			rendered := matchAny(wildcards)
			Expect(rendered).To(Equal(expected))
			// The literal must be raw (r'...') so match() gets a regex-typed
			// pattern, and its content must not contain a single quote (which
			// would terminate the literal) or control characters.
			Expect(rendered).To(HavePrefix(`r'^`))
			Expect(rendered).To(HaveSuffix(`$'`))
			re := rendered[2 : len(rendered)-1]
			Expect(re).ToNot(ContainSubstring("'"))
			for _, s := range match {
				Expect(s).To(MatchRegexp(re))
			}
			for _, s := range nomatch {
				Expect(s).NotTo(MatchRegexp(re))
			}
		},
		Entry("simple wildcards",
			[]string{"*a*", "b*", "*c", "d"},
			`r'^(.*a.*|b.*|.*c|d)$'`,
			[]string{"1a2", "b", "b/foo", "foo/c"},
			[]string{"/b", "x/", "foo", ""}),
		Entry("path wildcards",
			[]string{"*/status"},
			`r'^(.*/status)$'`,
			[]string{"foo/status", "/status"},
			[]string{"status", "/foo/status/x"}),
		// A single quote in a value must not terminate the raw literal: it is
		// rewritten to the equivalent \xNN regexp escape.
		Entry("single quote in value",
			[]string{"o'brien"},
			`r'^(o\x27brien)$'`,
			[]string{"o'brien"},
			[]string{"obrien"}),
		// Regex metacharacters keep their QuoteMeta backslash escapes.
		Entry("regex metacharacter in value",
			[]string{"a.b"},
			`r'^(a\.b)$'`,
			[]string{"a.b"},
			[]string{"axb"}),
		// A double quote is safe inside a raw literal.
		Entry("double quote in value",
			[]string{`x"y`},
			`r'^(x"y)$'`,
			[]string{`x"y`},
			[]string{"xy"}),
		// Control characters cannot appear in a single-line raw literal; they
		// are rewritten to \xNN escapes matching the same bytes.
		Entry("newline in value",
			[]string{"a\nb"},
			`r'^(a\x0ab)$'`,
			[]string{"a\nb"},
			[]string{"ab"}),
		// Multibyte UTF-8 characters must pass through byte-for-byte: the raw
		// literal is byte-oriented, so the event's UTF-8 bytes still match.
		Entry("non-ASCII identity",
			[]string{"José"},
			`r'^(José)$'`,
			[]string{"José"},
			[]string{"Jose", "JosÃ©"}),
		Entry("non-ASCII wildcard",
			[]string{"café*"},
			`r'^(café.*)$'`,
			[]string{"café", "café latte"},
			[]string{"cafe", "cafÃ©"}))
})
