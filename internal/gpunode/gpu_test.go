package gpunode

import "testing"

// a line captured from wingpu (RTX 5070 under WSL) on 2026-12-19
const smiWingpu = "NVIDIA GeForce RTX 5070, 621.47, 12227, 2038, 0, 47.00\n"

func TestParseSMI(t *testing.T) {
	got, err := parseSMI(smiWingpu)
	if err != nil {
		t.Fatal(err)
	}
	want := GPUStatus{Name: "NVIDIA GeForce RTX 5070", DriverVersion: "621.47", MemoryTotalMiB: 12227, MemoryUsedMiB: 2038, UtilPct: 0, TempC: 47}
	if got != want {
		t.Fatalf("parseSMI = %+v, want %+v", got, want)
	}
	if _, err := parseSMI("garbage"); err == nil {
		t.Fatal("garbage parsed")
	}
}
