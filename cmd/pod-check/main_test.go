package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsableCPUsPrefersQuotaRoundedUp(t *testing.T) {
	cases := []struct {
		cpuMax   string
		affinity int
		want     int
	}{
		{"150000 100000", 8, 2},  // 1.5 CPUs round up
		{"200000 100000", 8, 2},
		{"50000 100000", 8, 1},   // never below one
		{"800000 100000", 4, 4},  // a quota above the affinity changes nothing
		{"max 100000", 6, 6},
		{"", 3, 3}, // no cgroup file
	}
	for _, c := range cases {
		got, err := usableCPUs(c.cpuMax, c.affinity)
		if err != nil || got != c.want {
			t.Errorf("usableCPUs(%q, %d) = %d, %v; want %d", c.cpuMax, c.affinity, got, err, c.want)
		}
	}
	if _, err := usableCPUs("abc 100000", 4); err == nil {
		t.Error("a bad quota should be an error")
	}
}

func TestReadingFiguresAndJSONKeys(t *testing.T) {
	if got := freeCPUs(16, 3.04); got != 13 {
		t.Errorf("free = %v, want 13", got)
	}
	if got := freeCPUs(4, 9.5); got != 0 {
		t.Errorf("free is never negative, got %v", got)
	}
	if got := slowdown(2, 3.333); got != 1.67 {
		t.Errorf("slowdown = %v, want 1.67", got)
	}
	load, err := loadAverage("0.25 0.50 0.75 1/200 1234\n")
	if err != nil || load != 0.2 { // half rounds to even, as Python's round does
		t.Errorf("load = %v, %v; want 0.2", load, err)
	}
	line, _ := json.Marshal(newReading(16, 3.04, 4, 2.004, 2.5))
	want := `{"host_cpus":16,"load":3.04,"free":13,"workers":4,"single_s":2,"parallel_s":2.5,"slowdown":1.25}`
	if string(line) != want {
		t.Errorf("json = %s, want %s", line, want)
	}
}

func TestReadMachineFromFakeFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	files := machineFiles{
		online:  write("online", "0-15\n"),
		loadavg: write("loadavg", "3.04 2.0 1.0 1/100 5\n"),
		cpuMax:  write("cpu.max", "max 100000\n"),
		status:  write("status", "Name:\tx\nCpus_allowed_list:\t0-3,8\nMems_allowed:\t1\n"),
	}
	got, err := readMachineFrom(files, "linux")
	if err != nil || got != (Machine{HostCPUs: 16, Load: 3, Usable: 5}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	files.cpuMax = write("cpu.max", "200000 100000\n")
	if got, _ = readMachineFrom(files, "linux"); got.Usable != 2 {
		t.Errorf("quota should win over affinity, usable = %d", got.Usable)
	}
	files.cpuMax = filepath.Join(dir, "absent")
	if got, _ = readMachineFrom(files, "linux"); got.Usable != 5 {
		t.Errorf("no cpu.max should fall back to affinity, usable = %d", got.Usable)
	}
	if _, err = readMachineFrom(files, "windows"); err == nil || !strings.Contains(err.Error(), "only Linux") {
		t.Errorf("a platform without /proc should say so, got %v", err)
	}
}

func TestMaxWorkersCapsUsable(t *testing.T) {
	for _, c := range []struct{ usable, limit, want int }{{8, 0, 8}, {8, 4, 4}, {2, 4, 2}} {
		if got := capWorkers(c.usable, c.limit); got != c.want {
			t.Errorf("capWorkers(%d, %d) = %d, want %d", c.usable, c.limit, got, c.want)
		}
	}
}

func TestCPUTestTimesBothRunsWithTinyWork(t *testing.T) {
	tick := time.Unix(0, 0)
	clock := func() time.Time { tick = tick.Add(time.Second); return tick } // each timed run reads it twice: 1 s apart
	single, parallel := cpuTest(2, 1000, clock)
	if single != 1 || parallel != 1 {
		t.Errorf("single, parallel = %v, %v; want 1, 1", single, parallel)
	}
}

func TestRunVersionAndUsage(t *testing.T) {
	var out, errs bytes.Buffer
	if code := run([]string{"--version"}, &out, &errs); code != 0 || !strings.HasPrefix(out.String(), "pod-check v"+Version+" (agent-factory-tooling ") {
		t.Errorf("version: code %d, out %q", code, out.String())
	}
	if code := run([]string{"reading", "--max-workers", "-1"}, &out, &errs); code != 2 {
		t.Errorf("a negative cap should be a usage error, code %d", code)
	}
	if code := run(nil, &out, &errs); code != 2 {
		t.Errorf("no command should be a usage error, code %d", code)
	}
}
