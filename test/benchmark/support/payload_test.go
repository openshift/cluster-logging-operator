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

var _ = Describe("PayloadConfigDoc.PaddedTo", func() {
	render := func(msg string) string {
		return strings.NewReplacer(LoaderIDPlaceholder, "0", SeqPlaceholder, "1234567").Replace(msg) + "\n"
	}
	base := NewPayloadConfigDoc(1)

	It("pads every rendered line to about the requested size", func() {
		for _, t := range base.PaddedTo(512).Templates {
			Expect(len(render(t.Message))).To(BeNumerically("~", 512, 2), t.Message)
		}
	})

	It("keeps each message's start, its weight and the loader/seq suffix intact", func() {
		padded := base.PaddedTo(512)
		Expect(padded.Seed).To(Equal(base.Seed))
		for i, t := range padded.Templates {
			orig := strings.TrimSuffix(base.Templates[i].Message, idSuffix)
			Expect(t.Message).To(HavePrefix(orig))
			Expect(t.Message).To(HaveSuffix(idSuffix))
			Expect(t.Weight).To(Equal(base.Templates[i].Weight))
			Expect(render(t.Message)).To(MatchRegexp(`loader=[0-9]* seq=[0-9]*\n$`))
		}
	})

	It("pads with text that cannot change level detection", func() {
		for i, t := range base.PaddedTo(512).Templates {
			orig := strings.TrimSuffix(base.Templates[i].Message, idSuffix)
			pad := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(t.Message, orig), idSuffix))
			for _, word := range []string{"err", "warn", "info", "debug", "trace", "fatal", "crit", "notice", "emerg", "alert", "panic"} {
				Expect(pad).ToNot(ContainSubstring(word))
			}
		}
	})

	It("leaves the templates unchanged for a size of zero or below their length", func() {
		Expect(base.PaddedTo(0)).To(Equal(base))
		Expect(base.PaddedTo(50)).To(Equal(base))
	})

	It("does not modify the original document", func() {
		before := NewPayloadConfigDoc(1)
		base.PaddedTo(512)
		Expect(base).To(Equal(before))
	})
})
