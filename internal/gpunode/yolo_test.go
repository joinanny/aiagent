package gpunode

import (
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// yoloFixture writes a tiny YOLO-seg dataset: files maps a path relative to
// the dataset root to its content; "img:WxH" (png) and "jpg:WxH" make images.
func yoloFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		var w, h int
		switch {
		case parseSize(body, "png:", &w, &h):
			writeImage(t, p, w, h, false)
		case parseSize(body, "jpg:", &w, &h):
			writeImage(t, p, w, h, true)
		default:
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func parseSize(body, prefix string, w, h *int) bool {
	rest, ok := strings.CutPrefix(body, prefix)
	if !ok {
		return false
	}
	ws, hs, _ := strings.Cut(rest, "x")
	*w, *h = atoi(ws), atoi(hs)
	return true
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func writeImage(t *testing.T, p string, w, h int, isJPEG bool) {
	t.Helper()
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img := image.NewGray(image.Rect(0, 0, w, h))
	if isJPEG {
		err = jpeg.Encode(f, img, nil)
	} else {
		err = png.Encode(f, img)
	}
	if err != nil {
		t.Fatal(err)
	}
}

const twoClasses = "# comment\npath: somewhere/else\ntrain: images/train\nval: images/val\nnc: 2\nnames:\n  0: flame\n  1: smoke # trailing\n"

type testCOCO struct {
	Images []struct {
		ID       int    `json:"id"`
		FileName string `json:"file_name"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		NotExh   []int  `json:"not_exhaustive_category_ids"`
	} `json:"images"`
	Annotations []struct {
		ID           int         `json:"id"`
		ImageID      int         `json:"image_id"`
		CategoryID   int         `json:"category_id"`
		Segmentation [][]float64 `json:"segmentation"`
		BBox         []float64   `json:"bbox"`
		Area         float64     `json:"area"`
		IsCrowd      *int        `json:"iscrowd"`
		NoMask       bool        `json:"no_mask"`
	} `json:"annotations"`
	Categories []struct {
		ID            int    `json:"id"`
		Name          string `json:"name"`
		Supercategory string `json:"supercategory"`
	} `json:"categories"`
}

func readTestCOCO(t *testing.T, path string) testCOCO {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c testCOCO
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// snapshot lists every path with its size and mode, to prove the source is untouched.
func snapshot(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		b := ""
		if fi.Mode().IsRegular() {
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			b = string(raw)
		}
		out = append(out, p+"|"+fi.Mode().String()+"|"+b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestConvertYOLOWritesCOCOThatReadCOCOAccepts(t *testing.T) {
	src := yoloFixture(t, map[string]string{
		"data.yaml":          twoClasses,
		"images/train/a.png": "png:40x20",
		"images/train/b.jpg": "jpg:30x30",
		"images/train/c.png": "png:10x10", // no label file: a background image
		"images/val/v.png":   "png:100x50",
		// triangle (0,0) (20,0) (20,10) in a 40x20 image
		"labels/train/a.txt": "1 0 0 0.5 0 0.5 0.5\n",
		"labels/train/b.txt": "0 0.1 0.1 0.9 0.1 0.9 0.9 0.1 0.9\n\n",
		"labels/val/v.txt":   "0 0.5 0.5 1 0.5 1 1\n",
	})
	before := snapshot(t, src)
	dst := filepath.Join(t.TempDir(), "out")

	rep, err := ConvertYOLO(src, dst, YOLOOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.Classes, []string{"flame", "smoke"}) {
		t.Errorf("classes %v", rep.Classes)
	}
	if got := rep.Splits["train"]; got.Images != 3 || got.Annotations != 2 || got.Background != 1 {
		t.Errorf("train report %+v", got)
	}
	if got := rep.Splits["valid"]; got.Images != 1 || got.Annotations != 1 {
		t.Errorf("valid report %+v", got)
	}

	root, err := os.OpenRoot(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, err := readCOCO(root)
	if err != nil {
		t.Fatalf("readCOCO: %v", err)
	}
	if info.Images != 4 || !slices.Equal(info.Classes, []string{"flame", "smoke"}) {
		t.Errorf("readCOCO %+v", info)
	}

	c := readTestCOCO(t, filepath.Join(dst, "train", "_annotations.coco.json"))
	if len(c.Categories) != 2 || c.Categories[0].ID != 0 || c.Categories[0].Name != "flame" ||
		c.Categories[1].Supercategory != "smoke" {
		t.Errorf("categories %+v", c.Categories)
	}
	imgID := map[string]int{}
	for _, im := range c.Images {
		imgID[im.FileName] = im.ID
		if _, err := os.Stat(filepath.Join(dst, "train", im.FileName)); err != nil {
			t.Errorf("image %s not written: %v", im.FileName, err)
		}
	}
	if len(imgID) != 3 {
		t.Fatalf("images %+v", c.Images)
	}
	for _, an := range c.Annotations {
		if an.IsCrowd == nil || *an.IsCrowd != 0 {
			t.Errorf("annotation %d iscrowd %v", an.ID, an.IsCrowd)
		}
		switch an.ImageID {
		case imgID["a.png"]:
			if an.CategoryID != 1 || !slices.Equal(an.Segmentation[0], []float64{0, 0, 20, 0, 20, 10}) {
				t.Errorf("a.png annotation %+v", an)
			}
			if !slices.Equal(an.BBox, []float64{0, 0, 20, 10}) || !near(an.Area, 100) {
				t.Errorf("a.png bbox %v area %v, want [0 0 20 10] 100", an.BBox, an.Area)
			}
		case imgID["b.jpg"]:
			if !slices.Equal(an.BBox, []float64{3, 3, 24, 24}) || !near(an.Area, 576) {
				t.Errorf("b.jpg bbox %v area %v, want [3 3 24 24] 576", an.BBox, an.Area)
			}
		default:
			t.Errorf("annotation on unexpected image %d", an.ImageID)
		}
	}
	v := readTestCOCO(t, filepath.Join(dst, "valid", "_annotations.coco.json"))
	if len(v.Images) != 1 || v.Images[0].Width != 100 || v.Images[0].Height != 50 {
		t.Errorf("valid images %+v", v.Images)
	}
	if len(v.Categories) != 2 {
		t.Errorf("valid categories %+v", v.Categories)
	}
	if after := snapshot(t, src); !slices.Equal(before, after) {
		t.Error("source changed")
	}
}

func TestConvertYOLOSkipsAndReportsBadLines(t *testing.T) {
	src := yoloFixture(t, map[string]string{
		"data.yaml":          twoClasses,
		"images/train/a.png": "png:10x10",
		"labels/train/a.txt": strings.Join([]string{
			"0 0 0 1 0 1 1",         // good
			"2 0 0 1 0 1 1",         // class out of range
			"-1 0 0 1 0 1 1",        // negative class
			"1.5 0 0 1 0 1 1",       // class not an integer
			"0 0 0 1 0 1",           // odd count
			"0 0 0 1 0",             // too few
			"0 0 0 x 0 1 1",         // not a number
			"0 0 0 1.5 0 1 1",       // far outside 0..1
			"0 0 0 0.5 0 1 0",       // no area (collinear)
			"1 0 0 1.004 0 1.004 1", // slightly outside: clamped, kept
		}, "\n"),
		"images/val/v.png": "png:10x10",
		"labels/val/v.txt": "0 0 0 1 0 1 1\n",
	})
	dst := filepath.Join(t.TempDir(), "out")
	rep, err := ConvertYOLO(src, dst, YOLOOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.BadLines != 8 || rep.Splits["train"].Annotations != 2 {
		t.Errorf("bad lines %d, train %+v; want 8 bad, 2 annotations", rep.BadLines, rep.Splits["train"])
	}
	if len(rep.Problems) != 8 || !strings.Contains(rep.Problems[0], "labels/train/a.txt:2") {
		t.Errorf("problems %q", rep.Problems)
	}
	c := readTestCOCO(t, filepath.Join(dst, "train", "_annotations.coco.json"))
	if got := c.Annotations[1].Segmentation[0]; !slices.Equal(got, []float64{0, 0, 10, 0, 10, 10}) {
		t.Errorf("clamped polygon %v", got)
	}
}

func boxFixture(t *testing.T) string {
	return yoloFixture(t, map[string]string{
		"data.yaml":          twoClasses,
		"images/train/a.png": "png:20x10",
		"images/train/b.png": "png:20x10",
		"labels/train/a.txt": "0 0 0 1 0 1 1\n1 0.5 0.5 0.5 0.4\n", // polygon + box
		"labels/train/b.txt": "0 0 0 1 0 1 1\n",
		"images/val/v.png":   "png:10x10",
		"labels/val/v.txt":   "0 0 0 1 0 1 1\n",
	})
}

func TestConvertYOLOBoxOnlyLines(t *testing.T) {
	t.Run("skip-image is the default", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "out")
		rep, err := ConvertYOLO(boxFixture(t), dst, YOLOOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if rep.BoxLines != 1 || rep.DroppedImages != 1 || rep.Splits["train"].Images != 1 {
			t.Errorf("report %+v", rep)
		}
		if _, err := os.Stat(filepath.Join(dst, "train", "a.png")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("dropped image a.png was written: %v", err)
		}
	})
	t.Run("rect keeps a rectangle polygon", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "out")
		rep, err := ConvertYOLO(boxFixture(t), dst, YOLOOptions{BoxLines: BoxLinesRect})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Splits["train"].Annotations != 3 {
			t.Errorf("train %+v", rep.Splits["train"])
		}
		c := readTestCOCO(t, filepath.Join(dst, "train", "_annotations.coco.json"))
		an := c.Annotations[1] // a.png's box: cx 10 cy 5, 10 x 4 px
		if !slices.Equal(an.Segmentation[0], []float64{5, 3, 15, 3, 15, 7, 5, 7}) ||
			!slices.Equal(an.BBox, []float64{5, 3, 10, 4}) || !near(an.Area, 40) || an.CategoryID != 1 {
			t.Errorf("box annotation %+v", an)
		}
	})
	t.Run("skip drops the line and keeps the image", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "out")
		rep, err := ConvertYOLO(boxFixture(t), dst, YOLOOptions{BoxLines: BoxLinesSkip})
		if err != nil {
			t.Fatal(err)
		}
		if got := rep.Splits["train"]; got.Images != 2 || got.Annotations != 2 || rep.DroppedImages != 0 {
			t.Errorf("report %+v", rep)
		}
	})
	t.Run("unknown mode", func(t *testing.T) {
		if _, err := ConvertYOLO(boxFixture(t), filepath.Join(t.TempDir(), "out"), YOLOOptions{BoxLines: "fill"}); err == nil {
			t.Error("accepted box-lines fill")
		}
	})
}

func TestConvertYOLOKeepsBoxOnlyLinesAsNoMask(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "out")
	rep, err := ConvertYOLO(boxFixture(t), dst, YOLOOptions{BoxLines: BoxLinesNoMask})
	if err != nil {
		t.Fatal(err)
	}
	c := readTestCOCO(t, filepath.Join(dst, "train", "_annotations.coco.json"))
	var masked, noMask int
	for _, a := range c.Annotations {
		if a.Segmentation == nil {
			t.Errorf("annotation %d: segmentation is null, want a list", a.ID)
		}
		if !a.NoMask {
			masked++
			if len(a.Segmentation) != 1 {
				t.Errorf("masked annotation %d has %d polygons", a.ID, len(a.Segmentation))
			}
			continue
		}
		noMask++
		if len(a.Segmentation) != 0 {
			t.Errorf("no_mask annotation %d carries a shape: %v", a.ID, a.Segmentation)
		}
		if len(a.BBox) != 4 || a.BBox[2] <= 0 || a.BBox[3] <= 0 || a.Area <= 0 {
			t.Errorf("no_mask annotation %d: bbox %v area %g", a.ID, a.BBox, a.Area)
		}
	}
	if masked != 2 || noMask != 1 {
		t.Errorf("train has %d masked and %d no_mask annotations, want 2 and 1", masked, noMask)
	}
	if rep.DroppedImages != 0 || rep.Splits["train"].NoMask != 1 {
		t.Errorf("report %+v", rep)
	}
}

func notAnnotatedFixture(t *testing.T) string {
	return yoloFixture(t, map[string]string{
		"data.yaml":          twoClasses,
		"images/train/a.png": "png:10x10",
		"labels/train/a.txt": "0 0 0 1 0 1 1\n",
		"images/train/b.png": "png:10x10",
		"images/val/v.png":   "png:10x10",
		"labels/val/v.txt":   "0 0 0 1 0 1 1\n",
		"smoke_ignore.txt":   "a.png\r\n\nv.png\ngone.png\n",
		"none.txt":           "nothing.png\n",
	})
}

func TestConvertYOLOMarksClassesNotAnnotated(t *testing.T) {
	src, dst := notAnnotatedFixture(t), filepath.Join(t.TempDir(), "out")
	rep, err := ConvertYOLO(src, dst, YOLOOptions{NotAnnotated: map[string]string{"smoke": "smoke_ignore.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	for split, want := range map[string]map[string][]int{
		"train": {"a.png": {1}, "b.png": nil},
		"valid": {"v.png": {1}},
	} {
		for _, im := range readTestCOCO(t, filepath.Join(dst, split, "_annotations.coco.json")).Images {
			if !slices.Equal(im.NotExh, want[im.FileName]) {
				t.Errorf("%s/%s: not_exhaustive_category_ids %v, want %v", split, im.FileName, im.NotExh, want[im.FileName])
			}
		}
	}
	if rep.Splits["train"].NotExhaustive != 1 || rep.Splits["valid"].NotExhaustive != 1 || rep.UnknownListed != 1 {
		t.Errorf("report %+v", rep)
	}
	if !strings.Contains(strings.Join(rep.Problems, "\n"), "gone.png") {
		t.Errorf("problems %q do not name the listed image that does not exist", rep.Problems)
	}
}

func TestConvertYOLORefusesBadNotAnnotatedLists(t *testing.T) {
	src := notAnnotatedFixture(t)
	for name, m := range map[string]map[string]string{
		"unknown class":        {"steam": "smoke_ignore.txt"},
		"missing file":         {"smoke": "nope.txt"},
		"file outside src":     {"smoke": "../x.txt"},
		"matches no image":     {"smoke": "none.txt"},
		"one of two is broken": {"smoke": "smoke_ignore.txt", "flame": "none.txt"},
	} {
		dst := filepath.Join(t.TempDir(), "out")
		if _, err := ConvertYOLO(src, dst, YOLOOptions{NotAnnotated: m}); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Errorf("%s: left %s behind", name, dst)
		}
	}
}

func TestConvertYOLOMissingAndBadImages(t *testing.T) {
	src := yoloFixture(t, map[string]string{
		"data.yaml":              twoClasses,
		"images/train/a.png":     "png:10x10",
		"images/train/bad.jpg":   "not an image",
		"images/train/notes.txt": "ignored",
		"labels/train/a.txt":     "0 0 0 1 0 1 1\n",
		"labels/train/gone.txt":  "0 0 0 1 0 1 1\n", // no image
		"images/val/v.png":       "png:10x10",
	})
	outside := yoloFixture(t, map[string]string{"x.png": "png:10x10"})
	if err := os.Symlink(filepath.Join(outside, "x.png"), filepath.Join(src, "images", "train", "link.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.png", filepath.Join(src, "images", "train", "in.png")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	rep, err := ConvertYOLO(src, dst, YOLOOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.MissingImages != 1 || rep.BadImages != 3 || rep.Splits["train"].Images != 1 {
		t.Errorf("report %+v", rep)
	}
	if got := rep.Splits["valid"]; got.Images != 1 || got.Background != 1 {
		t.Errorf("valid without labels dir %+v", got)
	}
	if _, err := os.Lstat(filepath.Join(dst, "train", "link.png")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("symlinked image was written: %v", err)
	}
}

func TestConvertYOLOLinksOrCopies(t *testing.T) {
	src := boxFixture(t)
	dst := filepath.Join(t.TempDir(), "out")
	rep, err := ConvertYOLO(src, dst, YOLOOptions{BoxLines: BoxLinesRect})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := os.Stat(filepath.Join(src, "images", "train", "a.png"))
	b, _ := os.Stat(filepath.Join(dst, "train", "a.png"))
	if rep.Linked != 3 || rep.Copied != 0 || !os.SameFile(a, b) {
		t.Errorf("linked %d copied %d same %v", rep.Linked, rep.Copied, os.SameFile(a, b))
	}

	orig := linkFile
	linkFile = func(string, string) error { return &os.LinkError{Op: "link", Err: errors.New("cross-device link")} }
	defer func() { linkFile = orig }()
	dst2 := filepath.Join(t.TempDir(), "out")
	rep, err = ConvertYOLO(src, dst2, YOLOOptions{BoxLines: BoxLinesRect})
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := os.Stat(filepath.Join(dst2, "train", "a.png"))
	if rep.Copied != 3 || rep.Linked != 0 || os.SameFile(a, b2) || b2.Size() != a.Size() {
		t.Errorf("copy fallback: linked %d copied %d", rep.Linked, rep.Copied)
	}
}

func TestConvertYOLORefusesDst(t *testing.T) {
	src := boxFixture(t)
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "srclink")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	for name, dst := range map[string]string{
		"inside src":            filepath.Join(src, "coco"),
		"inside src by symlink": filepath.Join(link, "coco"),
		"src itself":            src,
		"parent of src":         filepath.Dir(src),
		"not empty":             full,
		"no parent":             filepath.Join(t.TempDir(), "a", "b"),
	} {
		t.Run(name, func(t *testing.T) {
			before := snapshot(t, src)
			if _, err := ConvertYOLO(src, dst, YOLOOptions{}); err == nil {
				t.Errorf("dst %s accepted", dst)
			}
			if !slices.Equal(before, snapshot(t, src)) {
				t.Error("source changed")
			}
		})
	}
	t.Run("empty dst is fine", func(t *testing.T) {
		if _, err := ConvertYOLO(src, t.TempDir(), YOLOOptions{}); err != nil {
			t.Error(err)
		}
	})
}

func TestConvertYOLOLeavesNothingOnFailure(t *testing.T) {
	src := yoloFixture(t, map[string]string{
		"data.yaml":          twoClasses,
		"images/train/a.png": "png:10x10",
		"labels/train/a.txt": "0 0.5 0.5 0.2 0.2\n", // box only: dropped, so valid ends empty too
		"images/val/v.png":   "png:10x10",
		"labels/val/v.txt":   "0 0.5 0.5 0.2 0.2\n",
	})
	parent := t.TempDir()
	if _, err := ConvertYOLO(src, filepath.Join(parent, "out"), YOLOOptions{}); err == nil ||
		!strings.Contains(err.Error(), "no images") {
		t.Fatalf("err %v, want a no-images refusal", err)
	}
	if es, _ := os.ReadDir(parent); len(es) != 0 {
		t.Errorf("left behind %v", es)
	}
}

func TestParseDataYAML(t *testing.T) {
	good := map[string]struct {
		yaml  string
		names []string
		dirs  []string // images:labels:out per split
	}{
		"map": {twoClasses, []string{"flame", "smoke"},
			[]string{"images/train:labels/train:train", "images/val:labels/val:valid"}},
		"list with test": {"train: ./images/train\nval: images/val\ntest: images/test\nnames:\n  - 'flame'\n  - \"smoke #1\"\n",
			[]string{"flame", "smoke #1"},
			[]string{"images/train:labels/train:train", "images/val:labels/val:valid", "images/test:labels/test:test"}},
		"flow, roboflow dirs": {"train: train/images\nval: valid/images\nnc: 3\nnames: ['a', b, \"c\"]\nroboflow:\n  workspace: x\n",
			[]string{"a", "b", "c"},
			[]string{"train/images:train/labels:train", "valid/images:valid/labels:valid"}},
	}
	for name, tc := range good {
		t.Run(name, func(t *testing.T) {
			spec, err := parseDataYAML([]byte(tc.yaml))
			if err != nil {
				t.Fatal(err)
			}
			var dirs []string
			for _, s := range spec.Splits {
				dirs = append(dirs, s.Images+":"+s.Labels+":"+s.Out)
			}
			if !slices.Equal(spec.Names, tc.names) || !slices.Equal(dirs, tc.dirs) {
				t.Errorf("names %q dirs %q", spec.Names, dirs)
			}
		})
	}
	bad := map[string]string{
		"no val":         "train: images/train\nnames: [a]\n",
		"no names":       "train: images/train\nval: images/val\n",
		"nc mismatch":    "train: images/train\nval: images/val\nnc: 3\nnames: [a, b]\n",
		"gap in ids":     "train: images/train\nval: images/val\nnames:\n  0: a\n  2: b\n",
		"absolute train": "train: /data/images/train\nval: images/val\nnames: [a]\n",
		"parent train":   "train: ../images/train\nval: images/val\nnames: [a]\n",
		"list of dirs":   "train: [images/a, images/b]\nval: images/val\nnames: [a]\n",
		"no images part": "train: pics/train\nval: images/val\nnames: [a]\n",
		"duplicate key":  "train: images/train\ntrain: images/x\nval: images/val\nnames: [a]\n",
		"not key: value": "train images/train\nval: images/val\nnames: [a]\n",
		"empty name":     "train: images/train\nval: images/val\nnames:\n  0: ''\n",
	}
	for name, y := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := parseDataYAML([]byte(y)); err == nil {
				t.Errorf("accepted %q", y)
			}
		})
	}
}
