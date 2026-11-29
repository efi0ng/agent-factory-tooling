package main

import (
	"runtime"
	"time"
)

// sink keeps each burn's result alive so the compiler cannot drop the loop.
var sink [256]uint64

func burn(iterations uint64, slot int) {
	var x uint64
	for i := uint64(0); i < iterations; i++ {
		x += i * i % 7
	}
	sink[slot%len(sink)] = x
}

// runWorkers times `workers` OS threads each doing the same burn at once. The threads exist before the clock starts.
func runWorkers(workers int, iterations uint64, clock func() time.Time) time.Duration {
	ready, done, start := make(chan struct{}), make(chan struct{}), make(chan struct{})
	for w := 0; w < workers; w++ {
		go func() {
			runtime.LockOSThread()
			ready <- struct{}{}
			<-start
			burn(iterations, w)
			done <- struct{}{}
		}()
	}
	for w := 0; w < workers; w++ {
		<-ready
	}
	began := clock()
	close(start)
	for w := 0; w < workers; w++ {
		<-done
	}
	return clock().Sub(began)
}

// calibrate is the iteration count that takes about `target` on one core, scaled from a timed run of at least 50 ms.
func calibrate(target time.Duration, clock func() time.Time) uint64 {
	n := uint64(1 << 20)
	for {
		elapsed := runWorkers(1, n, clock)
		if elapsed >= 50*time.Millisecond {
			return uint64(float64(n) * float64(target) / float64(elapsed))
		}
		n *= 2
	}
}

// cpuTest is the seconds one worker alone took, then `workers` at once, doing the same burn each.
func cpuTest(workers int, iterations uint64, clock func() time.Time) (single, parallel float64) {
	runtime.GOMAXPROCS(workers + 1) // one more than the workers, so the waiting main goroutine never holds a worker back
	return runWorkers(1, iterations, clock).Seconds(), runWorkers(workers, iterations, clock).Seconds()
}
