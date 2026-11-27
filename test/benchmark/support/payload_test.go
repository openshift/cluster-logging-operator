package support

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var (
	klogLine      = regexp.MustCompile(`^[IWEF]\d{4} `)
	timestampLine = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d+ [A-Z]+ `)
	keywordLine   = regexp.MustCompile(`^[A-Z][a-z]{2} +\d{1,2} \d{2}:\d{2}:\d{2} `)
)

// classifyLine returns the template family a corpus line belongs to, using the
// same anchors the family's level detection relies on.
func classifyLine(line string) string {
	switch {
	case klogLine.MatchString(line):
		return "klog"
	case strings.HasPrefix(line, "{"):
		return "json"
	case strings.Contains(line, "level="):
		return "logfmt"
	case timestampLine.MatchString(line):
		return "timestamp"
	case keywordLine.MatchString(line):
		return "keyword"
	default:
		return "plain"
	}
}

func TestGenerateCorpusDeterministic(t *testing.T) {
	first := GenerateCorpus(7, 500)
	second := GenerateCorpus(7, 500)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("GenerateCorpus(7, 500) produced different slices on repeated calls")
	}
	if len(first) != 500 {
		t.Fatalf("expected 500 lines, got %d", len(first))
	}
}

func TestGenerateCorpusDistribution(t *testing.T) {
	counts := map[string]int{}
	for _, line := range GenerateCorpus(1, 1000) {
		counts[classifyLine(line)]++
	}
	want := map[string]int{
		"klog":      400,
		"logfmt":    200,
		"json":      150,
		"timestamp": 100,
		"keyword":   100,
		"plain":     50,
	}
	for family, n := range want {
		if counts[family] != n {
			t.Errorf("family %s: got %d lines, want %d (all counts: %v)", family, counts[family], n, counts)
		}
	}
	if len(counts) != len(want) {
		t.Errorf("unexpected families present: %v", counts)
	}
}

func TestGenerateCorpusFormatCoverage(t *testing.T) {
	lines := GenerateCorpus(3, 600)
	seen := map[string]bool{}
	for i, line := range lines {
		if n := strings.Count(line, SeqToken); n != 1 {
			t.Fatalf("line %d: expected exactly one %s, found %d: %q", i, SeqToken, n, line)
		}
		family := classifyLine(line)
		seen[family] = true
		switch family {
		case "klog":
			if !klogLine.MatchString(line) {
				t.Errorf("line %d: klog anchor missing: %q", i, line)
			}
		case "logfmt":
			if !strings.Contains(line, "level=") {
				t.Errorf("line %d: logfmt level= missing: %q", i, line)
			}
		case "json":
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Errorf("line %d: json does not unmarshal: %v: %q", i, err, line)
			} else if _, ok := m["level"]; !ok {
				t.Errorf("line %d: json missing level key: %q", i, line)
			}
		case "timestamp":
			if !timestampLine.MatchString(line) {
				t.Errorf("line %d: timestamp anchor missing: %q", i, line)
			}
		case "keyword":
			if !keywordLine.MatchString(line) {
				t.Errorf("line %d: keyword anchor missing: %q", i, line)
			}
		case "plain":
			// classifyLine already ruled out every other family.
		}
	}
	for _, family := range []string{"klog", "logfmt", "json", "timestamp", "keyword", "plain"} {
		if !seen[family] {
			t.Errorf("family %s never generated", family)
		}
	}
}
