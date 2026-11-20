package helpers

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// jsonUnicodeEscape matches the \uXXXX escapes encoding/json emits for code points it
// cannot express as \" \\ \n \r or \t (e.g. control characters). VRL double-quoted
// strings only accept the brace form \u{XXXX}, so these must be rewritten.
var jsonUnicodeEscape = regexp.MustCompile(`\\u([0-9a-fA-F]{4})`)

// vrlInterpolation matches the {{..}} template markers VRL evaluates inside
// double-quoted strings. Data values must never be interpreted as interpolation.
var vrlInterpolation = regexp.MustCompile(`\{\{`)

// MarshalVRL renders v as a JSON value whose strings are safe to embed in VRL
// (Vector Remap Language) double-quoted string literals. It differs from
// json.Marshal in three ways, all required because VRL is not JSON:
//
//   - HTML characters must not be escaped: JSON's <-style escapes are
//     invalid VRL, so a value containing <, > or & would make Vector reject
//     the whole config.
//   - Any remaining \uXXXX escape (control characters) is rewritten to VRL's
//     brace form \u{XXXX}.
//   - {{ is escaped as \{{ so VRL does not evaluate it as string interpolation.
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
	s = jsonUnicodeEscape.ReplaceAllString(s, `\u{$1}`)
	s = vrlInterpolation.ReplaceAllString(s, `\{{`)
	return s, nil
}
