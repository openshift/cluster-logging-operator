package support

import (
	"encoding/json"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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

var _ = Describe("GenerateCorpus", func() {
	It("is deterministic for a given seed and size", func() {
		first := GenerateCorpus(7, 500)
		second := GenerateCorpus(7, 500)
		Expect(first).To(Equal(second), "GenerateCorpus(7, 500) produced different slices on repeated calls")
		Expect(first).To(HaveLen(500))
	})

	It("produces the expected family distribution", func() {
		counts := map[string]int{}
		for _, line := range GenerateCorpus(1, 1000) {
			counts[classifyLine(line)]++
		}
		Expect(counts).To(Equal(map[string]int{
			"klog":      400,
			"logfmt":    200,
			"json":      150,
			"timestamp": 100,
			"keyword":   100,
			"plain":     50,
		}))
	})

	It("covers every format with a valid anchor and one sequence token per line", func() {
		lines := GenerateCorpus(3, 600)
		seen := map[string]bool{}
		for i, line := range lines {
			Expect(strings.Count(line, SeqToken)).To(Equal(1), "line %d: expected exactly one %s: %q", i, SeqToken, line)
			family := classifyLine(line)
			seen[family] = true
			switch family {
			case "klog":
				Expect(klogLine.MatchString(line)).To(BeTrue(), "line %d: klog anchor missing: %q", i, line)
			case "logfmt":
				Expect(line).To(ContainSubstring("level="), "line %d: logfmt level= missing", i)
			case "json":
				var m map[string]any
				Expect(json.Unmarshal([]byte(line), &m)).To(Succeed(), "line %d: json does not unmarshal: %q", i, line)
				Expect(m).To(HaveKey("level"), "line %d: json missing level key: %q", i, line)
			case "timestamp":
				Expect(timestampLine.MatchString(line)).To(BeTrue(), "line %d: timestamp anchor missing: %q", i, line)
			case "keyword":
				Expect(keywordLine.MatchString(line)).To(BeTrue(), "line %d: keyword anchor missing: %q", i, line)
			case "plain":
				// classifyLine already ruled out every other family.
			}
		}
		for _, family := range []string{"klog", "logfmt", "json", "timestamp", "keyword", "plain"} {
			Expect(seen).To(HaveKeyWithValue(family, true), "family %s never generated", family)
		}
	})
})
