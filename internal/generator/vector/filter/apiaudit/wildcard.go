package apiaudit

import (
	"fmt"
	"io"
	"regexp"
	"strings"
)

// matchAny returns an anchored regexp that matches any of the wildcard strings,
// rendered as a VRL raw string literal (r'...') so match() receives a
// regex-typed pattern: a double-quoted string is rejected by VRL with
// "the parameter \"pattern\" expects the exact type regex".
func matchAny(wildcards []string) string {
	w := &strings.Builder{}
	anyWildcardRegexp(w, wildcards, "")
	return w.String()
}

// matchAnyPath returns an anchored regexp that matches an optional trailing "?.*"
// to match against the path part of a URI path with a query.
func matchAnyPath(wildcards []string) string {
	w := &strings.Builder{}
	anyWildcardRegexp(w, wildcards, `(\?.*)?`)
	return w.String()
}

// anyWildcardRegexp writes a VRL raw string literal containing an anchored
// regexp matching any of the given wildcards. The suffix is appended to the regex
// for each wildcard.
//
//nolint:errcheck
func anyWildcardRegexp(w io.Writer, wildcards []string, suffix string) {
	fmt.Fprint(w, `r'^(`)
	for i, wildcard := range wildcards {
		if i > 0 {
			fmt.Fprint(w, "|")
		}
		wildcardRegexp(w, wildcard)
	}
	fmt.Fprint(w, `)`)
	fmt.Fprint(w, suffix)
	fmt.Fprint(w, `$'`)
}

// rawLiteralSafe writes s with bytes that cannot appear inside a VRL raw string
// literal rewritten as \xNN regexp escapes, which match the same bytes: a
// single quote would terminate the literal, and control characters cannot
// appear in a single-line one. Other bytes — including the bytes of multibyte
// UTF-8 characters — are written unchanged: string(c) would re-encode a byte
// 0x80-0xFF as the UTF-8 encoding of its code point, corrupting non-ASCII
// identities such as "José" so the generated regex never matches them.
//
//nolint:errcheck
func rawLiteralSafe(w io.Writer, s string) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\'' || c < 0x20 || c == 0x7f {
			fmt.Fprintf(w, `\x%02x`, c)
		} else {
			w.Write([]byte{c})
		}
	}
}

// wildcardRegexp writes an unanchored regexp equivalent to wildcard with leading or trailing "*"
//
//nolint:errcheck
func wildcardRegexp(w io.Writer, wildcard string) {
	if strings.HasPrefix(wildcard, "*") {
		fmt.Fprint(w, ".*")
		wildcard = wildcard[1:]
	}
	if strings.HasSuffix(wildcard, "*") {
		rawLiteralSafe(w, regexp.QuoteMeta(wildcard[:len(wildcard)-1]))
		fmt.Fprint(w, ".*")
	} else {
		rawLiteralSafe(w, regexp.QuoteMeta(wildcard))
	}
}
