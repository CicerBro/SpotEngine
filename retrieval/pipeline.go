package retrieval

import (
	"slices"
	"time"
)

// The primary HEAD fetches run serially, even when the writer is a batch behind.
type headTuner struct {
	count, connections int
	depths             []int
	index, samples     int
	rates              [3]float64
	best               int
	bestRate           float64
	hold               int
}

func (t *headTuner) depth(count, connections int) int {
	if t.count != count || t.connections != connections {
		*t = headTuner{count: count, connections: connections}
		for _, depth := range []int{10, 5, 16, 25, 50, 100} {
			width := headChunkSize(count, connections, depth)
			if !slices.Contains(t.depths, width) {
				t.depths = append(t.depths, width)
			}
		}
	}
	return t.depths[t.index]
}

// Compare medians from equal-sized batches. A marginal gain does not justify
// changing the depth, and a single slow response should not decide a trial.
func (t *headTuner) observe(elapsed time.Duration) bool {
	if elapsed <= 0 || len(t.depths) < 2 {
		return false
	}
	if t.hold > 0 {
		t.hold--
		if t.hold == 0 {
			t.bestRate = 0
		}
		return false
	}
	t.rates[t.samples] = float64(t.count) / elapsed.Seconds()
	t.samples++
	if t.samples < len(t.rates) {
		return false
	}
	t.samples = 0
	slices.Sort(t.rates[:])
	if rate := t.rates[1]; rate > t.bestRate*1.03 {
		t.best, t.bestRate = t.index, rate
	}
	t.index++
	if t.index < len(t.depths) {
		return false
	}
	t.depths[0], t.depths[t.best] = t.depths[t.best], t.depths[0]
	t.best, t.index, t.hold = 0, 0, 30
	return true
}
