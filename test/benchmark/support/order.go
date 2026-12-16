package support

import (
	"math/rand/v2"
	"slices"
	"time"
)

// SweepOrder returns a copy of loaders in a seeded random order. The same seed
// always gives the same order, so a run can be replayed.
//
// Sweeps run in this order rather than in increasing loader count because an
// ordered sweep ties loader count to elapsed time. Anything that changes on
// the cluster during the run would then show up as slope in the fitted
// curves. In a shuffled sweep it shows up as scatter around the line instead.
func SweepOrder(loaders []int, seed int64) []int {
	out := slices.Clone(loaders)
	r := rand.New(rand.NewPCG(uint64(seed), 0))
	r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// NewOrderSeed returns a fresh, non-zero seed for SweepOrder.
func NewOrderSeed() int64 {
	if s := time.Now().UnixNano(); s != 0 {
		return s
	}
	return 1
}
