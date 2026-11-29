package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Reading is the one JSON line pod-check prints.
type Reading struct {
	HostCPUs  int     `json:"host_cpus"`
	Load      float64 `json:"load"`
	Free      float64 `json:"free"`
	Workers   int     `json:"workers"`
	SingleS   float64 `json:"single_s"`
	ParallelS float64 `json:"parallel_s"`
	Slowdown  float64 `json:"slowdown"`
}

// round rounds half to even, as Python's round does, so the figures match the reading this tool replaces.
func round(x float64, places int) float64 {
	scale := math.Pow10(places)
	return math.RoundToEven(x*scale) / scale
}

// countCPUs counts the CPUs in a kernel list such as "0-3,8,10-11".
func countCPUs(list string) (int, error) {
	count := 0
	for _, part := range strings.Split(strings.TrimSpace(list), ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		first, err := strconv.Atoi(lo)
		if err != nil {
			return 0, fmt.Errorf("bad CPU list %q", list)
		}
		last := first
		if isRange {
			if last, err = strconv.Atoi(hi); err != nil || last < first {
				return 0, fmt.Errorf("bad CPU list %q", list)
			}
		}
		count += last - first + 1
	}
	return count, nil
}

// usableCPUs is the CPUs the process may really use: the cgroup quota (cpu.max: "<quota> <period>" or "max <period>",
// rounded up) when set, else the affinity count, which ignores the quota.
func usableCPUs(cpuMax string, affinity int) (int, error) {
	fields := strings.Fields(cpuMax)
	if len(fields) == 2 && fields[0] != "max" {
		quota, err1 := strconv.Atoi(fields[0])
		period, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || period <= 0 {
			return 0, fmt.Errorf("bad cpu.max %q", cpuMax)
		}
		return max(1, min(affinity, (quota+period-1)/period)), nil
	}
	return max(1, affinity), nil
}

// loadAverage is the 1-minute load from /proc/loadavg text, rounded to one decimal.
func loadAverage(text string) (float64, error) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return 0, fmt.Errorf("empty loadavg")
	}
	load, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, fmt.Errorf("bad loadavg %q", text)
	}
	return round(load, 1), nil
}

// freeCPUs is the host's CPUs less its load. Inside a pod both are the whole host's.
func freeCPUs(hostCPUs int, load float64) float64 {
	return round(math.Max(float64(hostCPUs)-load, 0), 1)
}

func slowdown(single, parallel float64) float64 {
	return round(parallel/single, 2)
}

func newReading(hostCPUs int, load float64, workers int, single, parallel float64) Reading {
	return Reading{hostCPUs, load, freeCPUs(hostCPUs, load), workers, round(single, 2), round(parallel, 2), slowdown(single, parallel)}
}
