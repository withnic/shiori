package clock

import (
	"sync"
	"time"
)

// Clock provides the current time.
type Clock interface {
	Now() time.Time
}

// Sleeper pauses execution for a duration.
type Sleeper interface {
	Sleep(d time.Duration)
}

// RealClock returns the real wall-clock time.
type RealClock struct{}

func (RealClock) Now() time.Time {
	return time.Now()
}

// RealSleeper sleeps using time.Sleep.
type RealSleeper struct{}

func (RealSleeper) Sleep(d time.Duration) {
	time.Sleep(d)
}

// NoopSleeper implements Sleeper without sleeping.
type NoopSleeper struct{}

func (NoopSleeper) Sleep(time.Duration) {}

// FakeClock is a goroutine-safe controllable clock that implements both Clock and Sleeper.
// Calling Sleep(d) advances the clock by d without waiting in real time.
type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewFakeClock returns a FakeClock initialized to initial.
func NewFakeClock(initial time.Time) *FakeClock {
	return &FakeClock{now: initial}
}

func (f *FakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *FakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *FakeClock) Sleep(d time.Duration) {
	f.Advance(d)
}
