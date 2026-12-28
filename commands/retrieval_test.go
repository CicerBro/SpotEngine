package commands

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.laravel.com/console"

	"app/retrieval"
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

func TestBatchDisplayUsesStatusStreamColors(t *testing.T) {
	status := retrieval.HeadProgress{Open: 6, Opening: 4, Limit: 10, Completed: 110, Total: 3000, Elapsed: 2 * time.Second}
	display := newBatchDisplay(console.New(nil, io.Discard, os.Stderr), "spots", time.Time{})
	paint := console.New(nil, os.Stderr, os.Stderr).Paint
	line := display.headStatus(status)
	if !strings.Contains(line, paint(console.Warning, "6 open")) || !strings.Contains(line, paint(console.Accent, "110/3000")) {
		t.Fatalf("missing connection or progress highlight: %q", line)
	}
	status.Open, status.Opening = 10, 0
	if got := display.headStatus(status); !strings.Contains(got, paint(console.Success, "10 open")) {
		t.Fatalf("unexpected healthy connection display: %q", got)
	}
	times := display.stageTimes(98*time.Millisecond, 45*time.Second, time.Second, 2*time.Second)
	if times[0] != paint(console.Muted, "98ms") || times[1] != paint(console.Accent, "45s") {
		t.Fatalf("unexpected timing highlights: %q", times)
	}
	t.Log(line)
	t.Logf("Select %s | HEAD %s | Processing + fallback %s | DB write %s", times[0], times[1], times[2], times[3])
}

func TestBatchDisplayPlainText(t *testing.T) {
	status := retrieval.HeadProgress{Open: 6, Opening: 4, Limit: 10, Completed: 110, Total: 3000, Elapsed: 2 * time.Second}
	const want = "HEAD 110/3000 in 2s | NNTP connections: 6 open, 4 opening, limit 10"
	var log bytes.Buffer
	display := newBatchDisplay(console.New(nil, os.Stdout, &log), "spots", time.Time{})
	display.connections(10, 25)
	if display.headStatus(status) != want || strings.Contains(log.String(), "\x1b") {
		t.Fatalf("unexpected redirected output: %q %q", display.headStatus(status), log.String())
	}
	t.Setenv("NO_COLOR", "1")
	display = newBatchDisplay(console.New(nil, os.Stdout, os.Stderr), "spots", time.Time{})
	if got := display.headStatus(status); got != want {
		t.Fatalf("NO_COLOR status = %q", got)
	}
}

func TestEnrichSignalTimeoutForcesShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, abort := context.WithCancel(t.Context())
		defer abort()
		signals := make(chan os.Signal, 1)
		c := console.New(nil, io.Discard, io.Discard)
		c.Signals = signals
		stop := make(chan struct{})
		go watchEnrichSignals(ctx, c, stop, abort)
		signals <- os.Interrupt
		<-stop
		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatal("first interrupt canceled active requests")
		}
		time.Sleep(enrichDrainTimeout)
		synctest.Wait()
		if ctx.Err() == nil {
			t.Fatal("stalled requests survived the drain timeout")
		}
	})
}
