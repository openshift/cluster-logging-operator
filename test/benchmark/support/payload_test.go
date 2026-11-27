package support

import (
	"encoding/json"
	"math"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("NewPayloadConfigDoc", func() {
	It("carries the seed and the six level-format families with their weights", func() {
		doc := NewPayloadConfigDoc(7)
		Expect(doc.Seed).To(BeEquivalentTo(7))
		Expect(doc.Templates).To(HaveLen(12))
		var weights []float64
		for _, t := range doc.Templates {
			weights = append(weights, t.Weight)
		}
		Expect(weights).To(Equal([]float64{
			0.10, 0.10, 0.10, 0.10, // klog I/W/E/F
			0.05, 0.05, 0.05, 0.05, // logfmt warn/info/debug/error
			0.15, // json
			0.10, // timestamp/grok
			0.10, // keyword
			0.05, // plain
		}))

		msgs := doc.Templates
		// klog severity variants exercise every letter of the klog header parse
		Expect(msgs[0].Message).To(MatchRegexp(`^I\d{4} `))
		Expect(msgs[1].Message).To(MatchRegexp(`^W\d{4} `))
		Expect(msgs[2].Message).To(MatchRegexp(`^E\d{4} `))
		Expect(msgs[3].Message).To(MatchRegexp(`^F\d{4} `))
		// logfmt severity variants
		Expect(msgs[4].Message).To(ContainSubstring("level=warn "))
		Expect(msgs[5].Message).To(ContainSubstring("level=info "))
		Expect(msgs[6].Message).To(ContainSubstring("level=debug "))
		Expect(msgs[7].Message).To(ContainSubstring("level=error "))
		Expect(msgs[8].Message).To(HavePrefix("{"))
		Expect(msgs[9].Message).To(MatchRegexp(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d+ [A-Z]+ `))
		Expect(msgs[10].Message).To(MatchRegexp(`^[A-Z][a-z]{2} +\d{1,2} \d{2}:\d{2}:\d{2} `))
		Expect(msgs[11].Message).To(HavePrefix("successfully reconciled"))
	})

	It("ends every message with both placeholders exactly once", func() {
		for _, t := range NewPayloadConfigDoc(1).Templates {
			Expect(t.Message).To(HaveSuffix(" loader={{LOADER_ID}} seq={{SEQ}}"))
			Expect(strings.Count(t.Message, "{{SEQ}}")).To(Equal(1), t.Message)
			Expect(strings.Count(t.Message, "{{LOADER_ID}}")).To(Equal(1), t.Message)
		}
	})

	It("has weights summing to 1.0", func() {
		var sum float64
		for _, t := range NewPayloadConfigDoc(1).Templates {
			sum += t.Weight
		}
		Expect(math.Abs(sum - 1.0)).To(BeNumerically("<", 1e-9))
	})

	It("round-trips through JSON with the load-client field names", func() {
		doc := NewPayloadConfigDoc(42)
		raw, err := doc.JSON()
		Expect(err).ToNot(HaveOccurred())
		var back PayloadConfigDoc
		Expect(json.Unmarshal(raw, &back)).To(Succeed())
		Expect(back).To(Equal(doc))

		var generic map[string]any
		Expect(json.Unmarshal(raw, &generic)).To(Succeed())
		Expect(generic).To(HaveKey("seed"))
		Expect(generic).To(HaveKey("templates"))
		first := generic["templates"].([]any)[0].(map[string]any)
		Expect(first).To(HaveKey("weight"))
		Expect(first).To(HaveKey("message"))
	})
})
