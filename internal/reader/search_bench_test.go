package reader

import (
	"fmt"
	"testing"
)

// BenchmarkColdSearch is a search for what is on no page, made before any
// page is indexed, as the pages come in order.
func BenchmarkColdSearch(b *testing.B) {
	for _, n := range []int{1000, 2000, 4000, 8000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			a := searchApp(make([]string, n)...)
			for range b.N {
				a.index = index{}
				a.query = "x"
				a.find(1)
				for p := range n {
					a.indexPage(p, "abc", nil)
				}
				if a.found.waiting || a.found.page != -1 {
					b.Fatal("the search did not end")
				}
			}
		})
	}
}

// BenchmarkPlanIndex plans the index's last page of 8,000, from the first
// page on, while a search waits for it and while none does.
func BenchmarkPlanIndex(b *testing.B) {
	const n = 8000
	for _, waiting := range []bool{true, false} {
		b.Run(fmt.Sprint("waiting=", waiting), func(b *testing.B) {
			a := searchApp(make([]string, n)...)
			if waiting {
				a.query = "x"
				a.find(1)
			}
			for p := range n - 1 {
				a.indexPage(p, "abc", nil)
			}
			b.ResetTimer()
			for range b.N {
				a.plan, a.planned = [6][]task{}, map[task]int{}
				a.planIndex(0)
			}
		})
	}
}
