package commands

import (
	"testing"
	"time"
)

func TestBatchTiming(t *testing.T) {
	for _, tt := range []struct {
		processed int64
		elapsed   time.Duration
		speed     string
		eta       string
	}{
		{0, time.Second, "-- articles/s", "pending"},
		{500, 0, "-- articles/s", "pending"},
		{500, 4 * time.Second, "125.0 articles/s", "1m16s"},
		{9999, 10 * time.Second, "999.9 articles/s", "1s"},
		{10000, 10 * time.Second, "1000.0 articles/s", "0s"},
	} {
		speed, eta := batchTiming(tt.processed, 10000, tt.elapsed, "articles")
		if speed != tt.speed || eta != tt.eta {
			t.Errorf("%d processed in %s: got %q and %q, want %q and %q", tt.processed, tt.elapsed, speed, eta, tt.speed, tt.eta)
		}
	}
}
