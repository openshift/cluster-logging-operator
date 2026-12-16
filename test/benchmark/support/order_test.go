package support

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("SweepOrder", func() {
	loaders := []int{10, 20, 30, 40, 50, 60, 70, 80}

	It("returns a permutation of the loader counts", func() {
		Expect(SweepOrder(loaders, 42)).To(ConsistOf(loaders))
	})

	It("returns the same order for the same seed, so a run can be replayed", func() {
		Expect(SweepOrder(loaders, 42)).To(Equal(SweepOrder(loaders, 42)))
	})

	It("returns different orders for different seeds", func() {
		Expect(SweepOrder(loaders, 1)).ToNot(Equal(SweepOrder(loaders, 2)))
	})

	It("does not modify its input", func() {
		in := []int{10, 20, 30, 40}
		SweepOrder(in, 7)
		Expect(in).To(Equal([]int{10, 20, 30, 40}))
	})
})

var _ = Describe("NewOrderSeed", func() {
	It("returns a non-zero seed", func() {
		Expect(NewOrderSeed()).ToNot(BeZero())
	})
})
