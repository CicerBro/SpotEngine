package retrieval

import (
	"testing"
	"time"
)

func TestHeadChunkSizeBalancesPipelineRounds(t *testing.T) {
	for _, tc := range []struct {
		count, connections, depth, want int
	}{
		{4500, 43, 50, 35},
		{4300, 43, 50, 50},
		{4500, 43, 10, 10},
		{4500, 43, 0, 16},
		{51, 1, 50, 50},
		{2, 43, 50, 1},
	} {
		if got := headChunkSize(tc.count, tc.connections, tc.depth); got != tc.want {
			t.Errorf("chunk size for %+v = %d", tc, got)
		}
	}
}

func TestHeadTunerSelectsStableThroughputAndRetests(t *testing.T) {
	var tuner headTuner
	for round, winner := range []int{24, 5} {
		for trial := range 5 {
			depth := tuner.depth(2000, 43)
			elapsed := 5 * time.Second
			if depth == winner {
				elapsed = 4 * time.Second
			}
			for sample := range 3 {
				if sample == 2 {
					elapsed = 15 * time.Second
				}
				if got := tuner.observe(elapsed); got != (trial == 4 && sample == 2) {
					t.Fatalf("round %d trial %d sample %d selection = %t", round, trial, sample, got)
				}
			}
		}
		for range 30 {
			if depth := tuner.depth(2000, 43); depth != winner || tuner.bestRate != 500 {
				t.Fatalf("round %d held depth %d at %f HEADs/s", round, depth, tuner.bestRate)
			}
			tuner.observe(time.Second)
		}
	}
}

func TestHeadTunerResetsWhenCapacityChanges(t *testing.T) {
	var tuner headTuner
	if depth := tuner.depth(2000, 43); depth != 10 {
		t.Fatalf("initial depth = %d", depth)
	}
	for range 3 {
		tuner.observe(time.Second)
	}
	if depth := tuner.depth(2000, 43); depth != 5 {
		t.Fatalf("second trial = %d", depth)
	}
	if depth := tuner.depth(2000, 7); depth != 10 || tuner.bestRate != 0 {
		t.Fatalf("kept measurements across pool sizes: %+v", tuner)
	}
	if depth := tuner.depth(3, 7); depth != 1 || tuner.observe(time.Second) {
		t.Fatal("tiny batches should have only one effective depth")
	}
}
