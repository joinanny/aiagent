package gpunode

import (
	"reflect"
	"strings"
	"testing"
)

func TestRecipeFillsDefaultsAndRejectsOutOfRange(t *testing.T) {
	r, ok := findRecipe("rfdetr-seg", 0)
	if !ok {
		t.Fatal("rfdetr-seg recipe missing")
	}
	p := TrainParams{}
	if err := r.validate(&p); err != nil {
		t.Fatal(err)
	}
	want := TrainParams{Size: "nano", Epochs: 20, Batch: 4, Accum: 4, LR: 1e-4, Patience: 10}
	if !reflect.DeepEqual(p, want) {
		t.Fatalf("defaults %+v, want %+v", p, want)
	}
	bad := []TrainParams{
		{Size: "huge"},
		{Epochs: 1000},
		{Batch: -1},
		{LR: 1},
		{Size: "nano", Resolution: 100},  // below the minimum
		{Size: "nano", Resolution: 650},  // not a multiple of 12
		{Size: "small", Resolution: 300}, // not a multiple of 24
	}
	for _, b := range bad {
		if err := r.validate(&b); err == nil {
			t.Errorf("%+v accepted", b)
		}
	}
	ok2 := TrainParams{Size: "small", Resolution: 432, Epochs: 1}
	if err := r.validate(&ok2); err != nil {
		t.Errorf("small/432: %v", err)
	}
}

func TestRecipeTrainArgvIsFixedAndTyped(t *testing.T) {
	r, _ := findRecipe("rfdetr-seg", 0)
	p := TrainParams{Size: "nano", Epochs: 2, Batch: 2, Accum: 1, LR: 0.0002, Patience: 5, Resolution: 312}
	got := r.trainArgs(p, true)
	want := []string{"/opt/gpunode/train.py", "--data", "/data", "--out", "/out", "--size", "nano",
		"--epochs", "2", "--batch", "2", "--accum", "1", "--lr", "0.0002", "--patience", "5",
		"--resolution", "312", "--base", "/base/model.pth"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv\n got %q\nwant %q", got, want)
	}

	// a class name comes from the dataset; bound to its flag with = it stays one value
	p.SelectClasses = []string{"flame", "--out"}
	want = append(want, "--select-class=flame", "--select-class=--out")
	if got := r.trainArgs(p, true); !reflect.DeepEqual(got, want) {
		t.Fatalf("argv\n got %q\nwant %q", got, want)
	}
}

func TestPodmanArgsHardenTheContainer(t *testing.T) {
	spec := RunSpec{
		Name:       "gpunode-j-abc",
		Image:      "localhost/gpunode/rfdetr-seg:1",
		Entrypoint: "python",
		Args:       []string{"/opt/gpunode/train.py", "--data", "/data"},
		Mounts:     []Mount{{Host: "/w/u/datasets/d1", Container: "/data"}, {Host: "/w/u/jobs/j/out", Container: "/out", RW: true}},
		Env:        map[string]string{"GPUNODE_VRAM_FRACTION": "0.25", "A": "1"},
		GPU:        true,
		MemoryMiB:  8192,
		CPUs:       6,
	}
	got := podmanArgs(spec)
	want := []string{"run", "--rm", "--name", "gpunode-j-abc", "--label", "gpunode=1",
		"--network=none", "--cap-drop=all", "--security-opt=no-new-privileges",
		"--pids-limit=2048", "--memory=8192m", "--memory-swap=8192m", "--cpus=6", "--shm-size=2g",
		"--device", "nvidia.com/gpu=all",
		"-v", "/w/u/datasets/d1:/data:ro", "-v", "/w/u/jobs/j/out:/out:rw",
		"-e", "A=1", "-e", "GPUNODE_VRAM_FRACTION=0.25",
		"--entrypoint", "python", "localhost/gpunode/rfdetr-seg:1",
		"/opt/gpunode/train.py", "--data", "/data"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("podman args\n got %q\nwant %q", got, want)
	}
	for _, a := range got {
		if strings.Contains(a, "privileged") || strings.HasPrefix(a, "--network=host") {
			t.Errorf("unsafe flag %q", a)
		}
	}
}
