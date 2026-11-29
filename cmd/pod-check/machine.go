package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

// Machine is what the machine says about its CPUs.
type Machine struct {
	HostCPUs int
	Load     float64
	Usable   int
}

// machineFiles are the files readMachine reads; the test points them at fakes.
type machineFiles struct {
	online, loadavg, cpuMax, status string
}

var realFiles = machineFiles{
	online:  "/sys/devices/system/cpu/online",
	loadavg: "/proc/loadavg",
	cpuMax:  "/sys/fs/cgroup/cpu.max",
	status:  "/proc/self/status",
}

func readMachine() (Machine, error) { return readMachineFrom(realFiles, runtime.GOOS) }

func readMachineFrom(files machineFiles, goos string) (Machine, error) {
	if goos != "linux" {
		return Machine{}, fmt.Errorf("only Linux is supported (this is %s)", goos)
	}
	online, err := os.ReadFile(files.online)
	if err != nil {
		return Machine{}, err
	}
	hostCPUs, err := countCPUs(string(online))
	if err != nil {
		return Machine{}, err
	}
	loadText, err := os.ReadFile(files.loadavg)
	if err != nil {
		return Machine{}, err
	}
	load, err := loadAverage(string(loadText))
	if err != nil {
		return Machine{}, err
	}
	status, err := os.ReadFile(files.status)
	if err != nil {
		return Machine{}, err
	}
	affinity, err := allowedCPUs(string(status))
	if err != nil {
		return Machine{}, err
	}
	cpuMax, _ := os.ReadFile(files.cpuMax) // absent without a cgroup v2 quota: the affinity count stands
	usable, err := usableCPUs(strings.TrimSpace(string(cpuMax)), affinity)
	if err != nil {
		return Machine{}, err
	}
	return Machine{hostCPUs, load, usable}, nil
}

// allowedCPUs is the affinity count from /proc/self/status text (its Cpus_allowed_list line).
func allowedCPUs(status string) (int, error) {
	for _, line := range strings.Split(status, "\n") {
		if list, ok := strings.CutPrefix(line, "Cpus_allowed_list:"); ok {
			return countCPUs(list)
		}
	}
	return 0, fmt.Errorf("no Cpus_allowed_list in /proc/self/status")
}
