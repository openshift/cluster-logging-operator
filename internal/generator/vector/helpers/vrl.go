package helpers

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// jsonEscape matches a JSON escape encoding/json emits that VRL does not
// accept — the \uXXXX form for code points without a short escape, and the \b
// and \f short forms it emits for backspace and form feed — together with the
// run of backslashes before it. VRL double-quoted strings only accept the
// brace form \u{XXXX}; there is no \b or \f.
//
// The backslash run distinguishes real escapes from data: an even run before
// the escape-looking text means the run is an escaped data backslash and the
// uXXXX/b/f that follows is data to leave alone, while an odd run means the
// final backslash starts a real escape.
var jsonEscape = regexp.MustCompile(`(\\+)(?:u([0-9a-fA-F]{4})|[bf])`)

// vrlInterpolation matches the {{..}} template markers VRL evaluates inside
// double-quoted strings. Data values must never be interpreted as interpolation.
var vrlInterpolation = regexp.MustCompile(`\{\{`)

// vrlCloseMarker matches a }} closing template marker preceded by a run of
// backslashes, which in JSON output is an escaped data backslash. VRL's
// template scanner consumes the run's last backslash as part of a \}} marker
// escape and unescaping then drops it, so a value like "a\}}b" would lose its
// backslash. MarshalVRL inserts one extra backslash so the scanner consumes
// the inserted backslash instead and the data backslash survives.
var vrlCloseMarker = regexp.MustCompile(`(\\+)}}`)

// MarshalVRL renders v as a JSON value whose strings are safe to embed in VRL
// (Vector Remap Language) double-quoted string literals. It differs from
// json.Marshal in four ways, all required because VRL is not JSON:
//
//   - HTML characters must not be escaped: JSON's <-style escapes are
//     invalid VRL, so a value containing <, > or & would make Vector reject
//     the whole config.
//   - \uXXXX escapes (and the \b and \f short forms encoding/json emits for
//     backspace and form feed) are rewritten to VRL's brace form \u{XXXX},
//     the only unicode escape VRL accepts.
//   - {{ is escaped as \{{ so VRL does not evaluate it as string interpolation.
//   - a data backslash immediately before }} is protected from the template
//     scanner's \}} marker escape.
//
// String values round-trip exactly: what unmarshals from the JSON is what VRL
// sees at runtime.
func MarshalVRL(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	s := strings.TrimSuffix(buf.String(), "\n")
	s = jsonEscape.ReplaceAllStringFunc(s, rewriteJSONEscape)
	s = vrlCloseMarker.ReplaceAllStringFunc(s, func(m string) string {
		return m[:len(m)-2] + `\}}`
	})
	s = vrlInterpolation.ReplaceAllString(s, `\{{`)
	return s, nil
}

// rewriteJSONEscape rewrites one jsonEscape match, m = backslash run +
// (\uXXXX | \b | \f). An even backslash run means the run encodes a data
// backslash and the rest is data: m is returned unchanged.
func rewriteJSONEscape(m string) string {
	runEnd := strings.IndexFunc(m, func(r rune) bool { return r != '\\' })
	if runEnd%2 == 0 {
		return m
	}
	data := m[:runEnd-1]
	rest := m[runEnd:]
	switch rest[0] {
	case 'u':
		return data + `\u{` + rest[1:] + `}`
	case 'b':
		return data + `\u{0008}`
	default:
		return data + `\u{000c}`
	}
}
