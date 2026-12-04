package clock

import (
	"sync"
	"testing"
	"time"
)

func TestFakeClockAdvanceAndSleep(t *testing.T) {
	start := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	fc := NewFakeClock(start)

	var c Clock = fc
	var s Sleeper = fc

	if got := c.Now(); !got.Equal(start) {
		t.Fatalf("Now() = %v, want %v", got, start)
	}

	s.Sleep(50 * time.Millisecond)
	if got := c.Now(); !got.Equal(start.Add(50 * time.Millisecond)) {
		t.Fatalf("Now() after Sleep = %v, want %v", got, start.Add(50*time.Millisecond))
	}

	fc.Advance(2 * time.Second)
	want := start.Add(2*time.Second + 50*time.Millisecond)
	if got := c.Now(); !got.Equal(want) {
		t.Fatalf("Now() after Advance = %v, want %v", got, want)
	}
}

func TestFakeClockConcurrent(t *testing.T) {
	start := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	fc := NewFakeClock(start)

	const workers = 10
	const steps = 100
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for range steps {
				fc.Sleep(time.Millisecond)
				_ = fc.Now()
			}
		}()
	}
	wg.Wait()

	want := start.Add(workers * steps * time.Millisecond)
	if got := fc.Now(); !got.Equal(want) {
		t.Fatalf("Now() = %v, want %v", got, want)
	}
}

func TestNoopSleeper(t *testing.T) {
	var s Sleeper = NoopSleeper{}
	s.Sleep(10 * time.Second)
}
