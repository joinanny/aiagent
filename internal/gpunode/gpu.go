package gpunode

import (
	"context"
	"encoding/csv"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// GPUStatus is the card as nvidia-smi sees it. Under WSL (WDDM) per-process
// memory is not reported, so only the card's totals are here.
type GPUStatus struct {
	Name           string `json:"name"`
	DriverVersion  string `json:"driverVersion"`
	MemoryTotalMiB int    `json:"memoryTotalMiB"`
	MemoryUsedMiB  int    `json:"memoryUsedMiB"`
	UtilPct        int    `json:"utilPct"`
	TempC          int    `json:"tempC"`
}

// GPU reports the card's state.
type GPU interface {
	Status(ctx context.Context) (GPUStatus, error)
}

// NvidiaSMI runs nvidia-smi at Path (under WSL it is /usr/lib/wsl/lib/nvidia-smi).
type NvidiaSMI struct{ Path string }

func (n NvidiaSMI) Status(ctx context.Context) (GPUStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// fixed arguments, no shell
	out, err := exec.CommandContext(ctx, n.Path,
		"--query-gpu=name,driver_version,memory.total,memory.used,utilization.gpu,temperature.gpu",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return GPUStatus{}, fmt.Errorf("nvidia-smi: %w", err)
	}
	return parseSMI(string(out))
}

func parseSMI(out string) (GPUStatus, error) {
	r := csv.NewReader(strings.NewReader(out))
	r.TrimLeadingSpace = true
	rec, err := r.Read()
	if err != nil || len(rec) < 6 {
		return GPUStatus{}, fmt.Errorf("nvidia-smi output %q: %v", out, err)
	}
	// some fields come as "47.00"; "[N/A]" reads as 0
	num := func(s string) int {
		v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return int(math.Round(v))
	}
	return GPUStatus{
		Name:           rec[0],
		DriverVersion:  rec[1],
		MemoryTotalMiB: num(rec[2]),
		MemoryUsedMiB:  num(rec[3]),
		UtilPct:        num(rec[4]),
		TempC:          num(rec[5]),
	}, nil
}
