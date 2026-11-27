package support

import (
	"fmt"
	"math/rand"
)

// SeqToken is the placeholder embedded in every corpus line. The loader
// substitutes it with a sequence number at send time.
const SeqToken = "@SEQ@"

// family is one log-line template family with its share of the corpus.
type family struct {
	weight int
	render func(i int, seq string) string
}

var levelRotation = []string{"I", "W", "E", "F"}
var logfmtLevels = []string{"warn", "info", "debug", "error"}

// families are ordered so the cumulative weights walk 40/20/15/10/10/5.
var families = []family{
	{weight: 40, render: func(i int, seq string) string {
		lvl := levelRotation[i%len(levelRotation)]
		return fmt.Sprintf(`%s0920 14:22:00.089385 1 scheduler.go:592] "Successfully bound pod to node" seq=%s`, lvl, seq)
	}},
	{weight: 20, render: func(i int, seq string) string {
		lvl := logfmtLevels[i%len(logfmtLevels)]
		return fmt.Sprintf(`level=%s ts=2026-11-27T10:00:00Z logger=auth.provider msg="connection refused to 10.0.0.5:8080 attempt %s"`, lvl, seq)
	}},
	{weight: 15, render: func(_ int, seq string) string {
		return fmt.Sprintf(`{"level":"info","logger":"http.client","msg":"request completed with status 200 ref=%s"}`, seq)
	}},
	{weight: 10, render: func(_ int, seq string) string {
		return fmt.Sprintf(`2026-11-27 10:00:00.123 ERROR com.example.app - processing request %s took 42ms`, seq)
	}},
	{weight: 10, render: func(_ int, seq string) string {
		return fmt.Sprintf(`Apr 24 15:02:47 fedora gnome-session-binary[3056]: GnomeDesktop-WARNING: Could not create transient scope for %s`, seq)
	}},
	{weight: 5, render: func(_ int, seq string) string {
		return fmt.Sprintf(`successfully reconciled deployment frontend ref=%s`, seq)
	}},
}

// quotas splits size across families in proportion to their weights, using
// largest-remainder rounding so the counts sum to exactly size. Ties go to the
// earlier family.
func quotas(size int) []int {
	total := 0
	for _, f := range families {
		total += f.weight
	}
	counts := make([]int, len(families))
	remainders := make([]int, len(families))
	assigned := 0
	for i, f := range families {
		counts[i] = size * f.weight / total
		remainders[i] = size * f.weight % total
		assigned += counts[i]
	}
	for left := size - assigned; left > 0; left-- {
		best := 0
		for i := range remainders {
			if remainders[i] > remainders[best] {
				best = i
			}
		}
		counts[best]++
		remainders[best] = -1
	}
	return counts
}

// GenerateCorpus returns size payload lines covering the level-mix template
// families in the fixed 40/20/15/10/10/5 proportions. Family counts are exact
// for the given size; the seeded rng only decides their order, so the same seed
// and size always yield the same slice. Each line contains exactly one SeqToken.
func GenerateCorpus(seed int64, size int) []string {
	order := make([]int, 0, size)
	for idx, n := range quotas(size) {
		for k := 0; k < n; k++ {
			order = append(order, idx)
		}
	}
	rng := rand.New(rand.NewSource(seed))
	rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })

	lines := make([]string, 0, size)
	for i, idx := range order {
		lines = append(lines, families[idx].render(i, SeqToken))
	}
	return lines
}
