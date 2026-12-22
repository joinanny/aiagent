package gpunode

import (
	"fmt"
	"slices"
	"strconv"
)

// TrainParams are the only knobs a user may turn on a recipe. Each is checked
// against a range and passed to the container as one argv element; nothing a
// user sends is ever parsed by a shell.
type TrainParams struct {
	Size       string  `json:"size,omitempty"`
	Epochs     int     `json:"epochs,omitempty"`
	Batch      int     `json:"batch,omitempty"`
	Accum      int     `json:"accum,omitempty"`
	Resolution int     `json:"resolution,omitempty"`
	LR         float64 `json:"lr,omitempty"`
	Patience   int     `json:"patience,omitempty"`
	// SelectClasses are the classes whose mean validation mask AP picks the
	// checkpoint and drives early stopping; none = all classes.
	SelectClasses []string `json:"select_classes,omitempty"`
}

// Recipe is a fixed training and serving program baked into a container image.
type Recipe struct {
	Name           string `json:"name"`
	Version        int    `json:"version"`
	Description    string `json:"description"`
	Image          string `json:"image"`
	DefaultVRAMMiB int    `json:"defaultVramMiB"`

	partialLabels bool // understands no_mask and not_exhaustive_category_ids
	selectClasses bool // understands SelectClasses
}

// recipes lists every version of each recipe, oldest first. A version stays
// here as long as a model trained with it may be deployed: a model is served
// by the image that trained it. The tags are built by the admin from
// packaging/gpunode/<name>.
var recipes = []Recipe{{
	Name:           "rfdetr-seg",
	Version:        1,
	Description:    "The first RF-DETR-Seg recipe. Plain COCO datasets only: it refuses datasets with partial labels.",
	Image:          "localhost/gpunode/rfdetr-seg:1",
	DefaultVRAMMiB: 4096,
}, {
	Name:           "rfdetr-seg",
	Version:        2,
	Description:    "Version 3 without select_classes and per-class AP; its metrics are those of the last epoch, not of the saved checkpoint.",
	Image:          "localhost/gpunode/rfdetr-seg:2",
	DefaultVRAMMiB: 4096,
	partialLabels:  true,
}, {
	Name:    "rfdetr-seg",
	Version: 3,
	Description: "RF-DETR-Seg (Apache-2.0) instance segmentation, fine-tuned from COCO weights or from one of your model versions. " +
		"Dataset: COCO with polygon masks (train/ and valid/ each with _annotations.coco.json); classes come from the dataset " +
		"(e.g. flare_stack, flame, smoke, steam, cloud). size nano|small; resolution 0 = model default, else a multiple of 12 (nano) or 24 (small). " +
		"Partial labels: an annotation with no_mask=true trains box and class only; categories in an image's not_exhaustive_category_ids " +
		"are not trained as background there. select_classes picks the checkpoint by the mask AP of the named classes only.",
	Image:          "localhost/gpunode/rfdetr-seg:3",
	DefaultVRAMMiB: 4096,
	partialLabels:  true,
	selectClasses:  true,
}}

// findRecipe returns one version of a recipe; version 0 is the latest.
func findRecipe(name string, version int) (Recipe, bool) {
	for _, r := range slices.Backward(recipes) {
		if r.Name == name && (version == 0 || version == r.Version) {
			return r, true
		}
	}
	return Recipe{}, false
}

func inRange(name string, v *int, def, lo, hi int) error {
	if *v == 0 {
		*v = def
	}
	if *v < lo || *v > hi {
		return fmt.Errorf("%s %d: allowed %d-%d", name, *v, lo, hi)
	}
	return nil
}

// validate fills defaults and checks every field.
func (r Recipe) validate(p *TrainParams) error {
	if p.Size == "" {
		p.Size = "nano"
	}
	step := map[string]int{"nano": 12, "small": 24}[p.Size]
	if step == 0 {
		return fmt.Errorf("size %q: use nano or small", p.Size)
	}
	if p.Resolution != 0 && (p.Resolution < 192 || p.Resolution > 1200 || p.Resolution%step != 0) {
		return fmt.Errorf("resolution %d: 0 or a multiple of %d in 192-1200 for %s", p.Resolution, step, p.Size)
	}
	for _, c := range []struct {
		name          string
		v             *int
		def, lo, high int
	}{
		{"epochs", &p.Epochs, 20, 1, 300},
		{"batch", &p.Batch, 4, 1, 32},
		{"accum", &p.Accum, 4, 1, 32},
		{"patience", &p.Patience, 10, 1, 100},
	} {
		if err := inRange(c.name, c.v, c.def, c.lo, c.high); err != nil {
			return err
		}
	}
	if p.LR == 0 {
		p.LR = 1e-4
	}
	if p.LR < 1e-6 || p.LR > 1e-2 {
		return fmt.Errorf("lr %g: allowed 1e-6 to 1e-2", p.LR)
	}
	return nil
}

// checkSelectClasses fails unless every name is a class of the dataset, once.
func (r Recipe) checkSelectClasses(names []string, ds *Dataset) error {
	if len(names) > 0 && !r.selectClasses {
		return fmt.Errorf("select_classes: %s version %d does not know it; use recipe_version 3", r.Name, r.Version)
	}
	for i, n := range names {
		if !slices.Contains(ds.Classes, n) {
			return fmt.Errorf("select_classes: dataset %q has no class %q; it has %q", ds.Name, n, ds.Classes)
		}
		if slices.Contains(names[:i], n) {
			return fmt.Errorf("select_classes: %q is given twice", n)
		}
	}
	return nil
}

// trainArgs is the argv after the image's python entrypoint. Paths are the
// fixed mount points inside the container.
func (r Recipe) trainArgs(p TrainParams, base bool) []string {
	a := []string{"/opt/gpunode/train.py", "--data", "/data", "--out", "/out", "--size", p.Size,
		"--epochs", strconv.Itoa(p.Epochs), "--batch", strconv.Itoa(p.Batch), "--accum", strconv.Itoa(p.Accum),
		"--lr", strconv.FormatFloat(p.LR, 'g', -1, 64), "--patience", strconv.Itoa(p.Patience)}
	if p.Resolution != 0 {
		a = append(a, "--resolution", strconv.Itoa(p.Resolution))
	}
	if base {
		a = append(a, "--base", "/base/model.pth")
	}
	for _, c := range p.SelectClasses {
		a = append(a, "--select-class="+c) // one element, so a name that starts with - is no flag
	}
	return a
}

func (r Recipe) serveArgs() []string {
	return []string{"/opt/gpunode/serve.py", "--model", "/model", "--socket", "/run/gpunode/serve.sock"}
}
