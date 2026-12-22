package gpunode

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // image.DecodeConfig for .jpg
	_ "image/png"  // image.DecodeConfig for .png
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Box-only YOLO lines ("cls cx cy w h") in a segmentation dataset have no
// shape. YOLOOptions.BoxLines says what to do with them.
const (
	BoxLinesSkipImage = "skip-image" // leave out every image that has one (default)
	BoxLinesRect      = "rect"       // keep them as a rectangle polygon
	BoxLinesSkip      = "skip"       // drop the line, keep the image
	BoxLinesNoMask    = "no-mask"    // keep the box as a no_mask annotation without a shape
)

// YOLOOptions tune ConvertYOLO.
type YOLOOptions struct {
	BoxLines string // BoxLinesSkipImage when empty
	// NotAnnotated maps a class name to a file in src that lists, one image
	// file name per line, the images where that class was not labelled. They
	// get the class in not_exhaustive_category_ids.
	NotAnnotated map[string]string
}

// YOLOSplit counts what one output split holds.
type YOLOSplit struct {
	Images        int `json:"images"`
	Annotations   int `json:"annotations"`
	Background    int `json:"background"`            // images with no annotation
	NoMask        int `json:"no_mask_annotations"`   // annotations with a box but no shape
	NotExhaustive int `json:"not_exhaustive_images"` // images where a class was not labelled
}

// YOLOReport says what ConvertYOLO wrote and what it left out.
type YOLOReport struct {
	Source        string               `json:"source"`
	BoxLinesMode  string               `json:"box_lines_mode"`
	Classes       []string             `json:"classes"`
	Splits        map[string]YOLOSplit `json:"splits"`
	Linked        int                  `json:"linked"`
	Copied        int                  `json:"copied"`
	BadLines      int                  `json:"bad_lines"`
	BoxLines      int                  `json:"box_lines"`
	DroppedImages int                  `json:"dropped_images"` // images left out for box-only lines
	BadImages     int                  `json:"bad_images"`     // unreadable images, symlinks
	MissingImages int                  `json:"missing_images"` // label files without an image
	UnknownListed int                  `json:"unknown_listed"` // names in a NotAnnotated list without an image
	Problems      []string             `json:"problems,omitempty"`
}

const maxProblems = 50

func (r *YOLOReport) problem(format string, a ...any) {
	if len(r.Problems) < maxProblems {
		r.Problems = append(r.Problems, fmt.Sprintf(format, a...))
	}
}

// linkFile is os.Link; tests replace it to force the copy fallback.
var linkFile = os.Link

// ConvertYOLO turns a YOLO-seg dataset (data.yaml, images/<split>,
// labels/<split>/*.txt with normalised polygons) into the Roboflow-style COCO
// layout that readCOCO and the rfdetr-seg recipe take: train/, valid/ and an
// optional test/, each with the images and _annotations.coco.json. Images are
// hard-linked when src and dst share a filesystem, else copied. src is only
// read. dst must not exist or be an empty directory, and must not overlap src.
// The output is built in a temporary directory beside dst and renamed into
// place only after readCOCO accepts it.
func ConvertYOLO(src, dst string, opt YOLOOptions) (YOLOReport, error) {
	mode := opt.BoxLines
	if mode == "" {
		mode = BoxLinesSkipImage
	}
	if !slices.Contains([]string{BoxLinesSkipImage, BoxLinesRect, BoxLinesSkip, BoxLinesNoMask}, mode) {
		return YOLOReport{}, fmt.Errorf("box-lines %q: want %s, %s, %s or %s", mode, BoxLinesSkipImage, BoxLinesRect, BoxLinesSkip, BoxLinesNoMask)
	}
	srcDir, dstDir, err := convertPaths(src, dst)
	if err != nil {
		return YOLOReport{}, err
	}
	sroot, err := os.OpenRoot(srcDir)
	if err != nil {
		return YOLOReport{}, err
	}
	defer sroot.Close()
	yb, err := sroot.ReadFile("data.yaml")
	if err != nil {
		return YOLOReport{}, fmt.Errorf("data.yaml: %w", err)
	}
	spec, err := parseDataYAML(yb)
	if err != nil {
		return YOLOReport{}, fmt.Errorf("data.yaml: %w", err)
	}
	lists, err := readImageLists(sroot, spec.Names, opt.NotAnnotated)
	if err != nil {
		return YOLOReport{}, err
	}

	var rb [6]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return YOLOReport{}, err
	}
	tmp := dstDir + ".tmp-" + hex.EncodeToString(rb[:])
	if err := os.Mkdir(tmp, 0o755); err != nil {
		return YOLOReport{}, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(tmp)
		}
	}()

	rep := YOLOReport{Source: srcDir, BoxLinesMode: mode, Classes: spec.Names, Splits: map[string]YOLOSplit{}}
	c := converter{src: sroot, srcDir: srcDir, tmp: tmp, mode: mode, names: spec.Names, lists: lists, rep: &rep}
	for _, sp := range spec.Splits {
		if err := c.split(sp); err != nil {
			return rep, err
		}
	}
	for _, name := range []string{"train", "valid"} {
		if rep.Splits[name].Images == 0 {
			return rep, fmt.Errorf("split %s has no images after conversion", name)
		}
	}
	for _, l := range lists {
		if err := l.checkUsed(&rep); err != nil {
			return rep, err
		}
	}

	troot, err := os.OpenRoot(tmp)
	if err != nil {
		return rep, err
	}
	_, err = readCOCO(troot)
	troot.Close()
	if err != nil {
		return rep, fmt.Errorf("output fails the dataset check: %w", err)
	}
	rj, err := json.MarshalIndent(rep, "", " ")
	if err != nil {
		return rep, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "convert_report.json"), rj, 0o644); err != nil {
		return rep, err
	}
	if err := os.Remove(dstDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return rep, err
	}
	if err := os.Rename(tmp, dstDir); err != nil {
		return rep, err
	}
	ok = true
	return rep, nil
}

// convertPaths resolves src and dst (symlinks included) and refuses a dst
// inside src or one that holds anything (which covers a dst above src).
func convertPaths(src, dst string) (string, string, error) {
	if src == "" || dst == "" {
		return "", "", errors.New("need --src and --dst")
	}
	s, err := filepath.Abs(src)
	if err != nil {
		return "", "", err
	}
	if s, err = filepath.EvalSymlinks(s); err != nil {
		return "", "", fmt.Errorf("src: %w", err)
	}
	if fi, err := os.Stat(s); err != nil || !fi.IsDir() {
		return "", "", fmt.Errorf("src %s is not a directory", src)
	}
	d, err := filepath.Abs(dst)
	if err != nil {
		return "", "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(d))
	if err != nil {
		return "", "", fmt.Errorf("dst parent: %w", err)
	}
	d = filepath.Join(parent, filepath.Base(d))
	if fi, err := os.Lstat(d); err == nil {
		if !fi.IsDir() {
			return "", "", fmt.Errorf("dst %s exists and is not a directory", dst)
		}
		f, err := os.Open(d)
		if err != nil {
			return "", "", err
		}
		names, _ := f.Readdirnames(1)
		f.Close()
		if len(names) > 0 {
			return "", "", fmt.Errorf("dst %s is not empty", dst)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	if within(d, s) {
		return "", "", fmt.Errorf("dst %s and src %s overlap", dst, src)
	}
	return s, d, nil
}

// within reports whether p is dir or below it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// imageList names the images where one class was not labelled. seen turns
// true for a name once an image with it turns up in a split.
type imageList struct {
	class int
	file  string
	seen  map[string]bool
}

// readImageLists reads the files of YOLOOptions.NotAnnotated, in class order.
func readImageLists(src *os.Root, names []string, files map[string]string) ([]imageList, error) {
	for name := range files {
		if !slices.Contains(names, name) {
			return nil, fmt.Errorf("not-annotated class %q is not one of %s", name, strings.Join(names, ", "))
		}
	}
	var lists []imageList
	for class, name := range names {
		file, ok := files[name]
		if !ok {
			continue
		}
		b, err := src.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("not-annotated list for %s: %w", name, err)
		}
		l := imageList{class: class, file: file, seen: map[string]bool{}}
		for line := range strings.Lines(string(b)) {
			if line = strings.TrimSpace(line); line != "" {
				l.seen[line] = false
			}
		}
		lists = append(lists, l)
	}
	return lists, nil
}

// checkUsed reports listed names that no split has, and fails when none of
// them is known: such a list would silently mark nothing.
func (l imageList) checkUsed(rep *YOLOReport) error {
	var unknown []string
	for name, seen := range l.seen {
		if !seen {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == len(l.seen) {
		return fmt.Errorf("%s names no image of this dataset (want one image file name per line)", l.file)
	}
	slices.Sort(unknown)
	rep.UnknownListed += len(unknown)
	for _, name := range unknown {
		rep.problem("%s: no image %q", l.file, name)
	}
	return nil
}

type converter struct {
	src    *os.Root
	srcDir string
	tmp    string
	mode   string
	names  []string
	lists  []imageList
	rep    *YOLOReport
}

type cocoOutImage struct {
	ID       int    `json:"id"`
	FileName string `json:"file_name"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	// NotExhaustive lists the categories not labelled in this image (LVIS name).
	NotExhaustive []int `json:"not_exhaustive_category_ids,omitempty"`
}

type cocoOutAnn struct {
	ID           int         `json:"id"`
	ImageID      int         `json:"image_id"`
	CategoryID   int         `json:"category_id"`
	Segmentation [][]float64 `json:"segmentation"`
	BBox         [4]float64  `json:"bbox"`
	Area         float64     `json:"area"`
	IsCrowd      int         `json:"iscrowd"`
	NoMask       bool        `json:"no_mask,omitempty"` // only the box is known
}

type cocoOutCat struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	Supercategory string `json:"supercategory"`
}

type cocoOut struct {
	Info        map[string]string `json:"info"`
	Licenses    []struct{}        `json:"licenses"`
	Categories  []cocoOutCat      `json:"categories"`
	Images      []cocoOutImage    `json:"images"`
	Annotations []cocoOutAnn      `json:"annotations"`
}

var imageExts = []string{".jpg", ".jpeg", ".png"}

func (c *converter) split(sp yoloSplit) error {
	images, err := c.listDir(sp.Images)
	if err != nil {
		return fmt.Errorf("split %s: %w", sp.Name, err)
	}
	labels, err := c.listDir(sp.Labels)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("split %s: %w", sp.Name, err)
	}
	out := filepath.Join(c.tmp, sp.Out)
	if err := os.Mkdir(out, 0o755); err != nil {
		return err
	}
	doc := cocoOut{Info: map[string]string{"description": "converted from YOLO by gpunode dataset convert-yolo"},
		Licenses: []struct{}{}, Images: []cocoOutImage{}, Annotations: []cocoOutAnn{}}
	for i, n := range c.names {
		doc.Categories = append(doc.Categories, cocoOutCat{ID: i, Name: n, Supercategory: n})
	}

	stems := map[string]bool{}
	var st YOLOSplit
	for _, e := range images {
		name := e.Name()
		ext := strings.ToLower(path.Ext(name))
		if !slices.Contains(imageExts, ext) {
			continue
		}
		rel := path.Join(sp.Images, name)
		stem := strings.TrimSuffix(name, path.Ext(name))
		stems[stem] = true
		var notExhaustive []int
		for _, l := range c.lists {
			if _, listed := l.seen[name]; listed {
				l.seen[name] = true
				notExhaustive = append(notExhaustive, l.class)
			}
		}
		if !e.Type().IsRegular() {
			c.rep.BadImages++
			c.rep.problem("%s: not a regular file, skipped", rel)
			continue
		}
		w, h, err := c.imageSize(rel)
		if err != nil {
			c.rep.BadImages++
			c.rep.problem("%s: %v, skipped", rel, err)
			continue
		}
		lrel := path.Join(sp.Labels, stem+".txt")
		var anns []cocoOutAnn
		dropped := false
		if lb, err := c.src.ReadFile(lrel); err == nil {
			anns, dropped = c.parseLabels(lrel, lb, w, h)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if dropped {
			c.rep.DroppedImages++
			continue
		}
		if err := c.place(rel, filepath.Join(out, name)); err != nil {
			return err
		}
		id := len(doc.Images)
		doc.Images = append(doc.Images, cocoOutImage{ID: id, FileName: name, Width: w, Height: h, NotExhaustive: notExhaustive})
		if len(notExhaustive) > 0 {
			st.NotExhaustive++
		}
		for _, a := range anns {
			if a.NoMask {
				st.NoMask++
			}
			a.ID, a.ImageID = len(doc.Annotations), id
			doc.Annotations = append(doc.Annotations, a)
		}
		st.Images++
		st.Annotations += len(anns)
		if len(anns) == 0 {
			st.Background++
		}
	}
	for _, e := range labels {
		stem, isTxt := strings.CutSuffix(e.Name(), ".txt")
		if isTxt && !stems[stem] {
			c.rep.MissingImages++
			c.rep.problem("%s: no image for this label file, skipped", path.Join(sp.Labels, e.Name()))
		}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "_annotations.coco.json"), b, 0o644); err != nil {
		return err
	}
	c.rep.Splits[sp.Out] = st
	return nil
}

func (c *converter) listDir(rel string) ([]os.DirEntry, error) {
	f, err := c.src.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	es, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(es, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return es, nil
}

func (c *converter) imageSize(rel string) (int, int, error) {
	f, err := c.src.Open(rel)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, fmt.Errorf("unreadable image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, errors.New("image has no size")
	}
	return cfg.Width, cfg.Height, nil
}

// place hard-links the source image to dst, or copies it when linking fails
// (another filesystem).
func (c *converter) place(rel, dst string) error {
	if err := linkFile(filepath.Join(c.srcDir, filepath.FromSlash(rel)), dst); err == nil {
		c.rep.Linked++
		return nil
	}
	in, err := c.src.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	w, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, in)
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("copy %s: %w", rel, err)
	}
	c.rep.Copied++
	return nil
}

// parseLabels turns one label file into annotations in pixels. Bad lines are
// skipped and reported. dropped is true when the image must be left out
// (a box-only line in skip-image mode).
func (c *converter) parseLabels(rel string, b []byte, w, h int) (anns []cocoOutAnn, dropped bool) {
	for i, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		a, isBox, err := yoloLine(f, len(c.names), float64(w), float64(h))
		if err != nil {
			c.rep.BadLines++
			c.rep.problem("%s:%d: %v, skipped", rel, i+1, err)
			continue
		}
		if isBox {
			c.rep.BoxLines++
			switch c.mode {
			case BoxLinesSkipImage:
				dropped = true
				continue
			case BoxLinesSkip:
				continue
			case BoxLinesNoMask:
				a.NoMask, a.Segmentation = true, [][]float64{}
			}
		}
		anns = append(anns, a)
	}
	if dropped {
		return nil, true
	}
	return anns, false
}

// coordSlack lets a normalised coordinate stray this far outside [0, 1]
// (rounding in labelling tools) before it is clamped; further is an error.
const coordSlack = 0.01

func yoloLine(f []string, nc int, w, h float64) (cocoOutAnn, bool, error) {
	var a cocoOutAnn
	cls, err := strconv.Atoi(f[0])
	if err != nil {
		return a, false, fmt.Errorf("class %q is not an integer", f[0])
	}
	if cls < 0 || cls >= nc {
		return a, false, fmt.Errorf("class %d out of range 0..%d", cls, nc-1)
	}
	n := len(f) - 1
	if n != 4 && (n < 6 || n%2 != 0) {
		return a, false, fmt.Errorf("%d numbers: want 4 (box) or an even count of at least 6 (polygon)", n)
	}
	v := make([]float64, n)
	for i, s := range f[1:] {
		x, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return a, false, fmt.Errorf("value %q is not a number", s)
		}
		v[i] = x
	}
	isBox := n == 4
	if isBox {
		cx, cy, bw, bh := v[0], v[1], v[2], v[3]
		if bw <= 0 || bh <= 0 {
			return a, true, errors.New("box has no size")
		}
		x0, y0, x1, y1 := cx-bw/2, cy-bh/2, cx+bw/2, cy+bh/2
		v = []float64{x0, y0, x1, y0, x1, y1, x0, y1}
	}
	poly := make([]float64, len(v))
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for i, x := range v {
		if x < -coordSlack || x > 1+coordSlack {
			return a, isBox, fmt.Errorf("coordinate %g outside 0..1", x)
		}
		x = min(max(x, 0), 1)
		scale := w
		if i%2 == 1 {
			scale = h
		}
		p := math.Round(x*scale*100) / 100
		poly[i] = p
		if i%2 == 0 {
			minX, maxX = min(minX, p), max(maxX, p)
		} else {
			minY, maxY = min(minY, p), max(maxY, p)
		}
	}
	area := 0.0
	for i := 0; i < len(poly); i += 2 {
		j := (i + 2) % len(poly)
		area += poly[i]*poly[j+1] - poly[j]*poly[i+1]
	}
	area = math.Round(math.Abs(area)/2*100) / 100
	if area <= 0 || maxX <= minX || maxY <= minY {
		return a, isBox, errors.New("shape has no area")
	}
	a.CategoryID = cls
	a.Segmentation = [][]float64{poly}
	a.BBox = [4]float64{minX, minY, math.Round((maxX-minX)*100) / 100, math.Round((maxY-minY)*100) / 100}
	a.Area = area
	return a, isBox, nil
}

// yoloSplit is one split of a YOLO dataset: its image and label directories
// relative to the dataset root, and the COCO split it becomes.
type yoloSplit struct {
	Name, Images, Labels, Out string
}

type yoloSpec struct {
	Names  []string
	Splits []yoloSplit
}

// parseDataYAML reads the small subset of YAML that Ultralytics data.yaml
// files use: top-level "key: value" lines, comments, and names as an indented
// "N: name" map, an indented "- name" list, or a flow [a, b] list. path: is
// ignored (it often names the machine the set was built on); train/val/test
// are taken relative to the dataset directory.
func parseDataYAML(b []byte) (yoloSpec, error) {
	var spec yoloSpec
	top := map[string]string{}
	var block []string // indented lines under names:
	inNames := false
	for i, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimRight(stripComment(raw), " \t\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		indented := line[0] == ' ' || line[0] == '\t'
		if indented {
			if inNames {
				block = append(block, strings.TrimSpace(line))
			}
			continue
		}
		key, val, found := strings.Cut(line, ":")
		if !found {
			return spec, fmt.Errorf("line %d: want key: value", i+1)
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if _, dup := top[key]; dup {
			return spec, fmt.Errorf("line %d: %s given twice", i+1, key)
		}
		top[key] = val
		inNames = key == "names" && val == ""
	}

	names, err := parseNames(top["names"], block)
	if err != nil {
		return spec, err
	}
	if s, has := top["nc"]; has {
		if n, err := strconv.Atoi(s); err != nil || n != len(names) {
			return spec, fmt.Errorf("nc %s does not match %d names", s, len(names))
		}
	}
	spec.Names = names
	for _, sp := range []struct{ key, out string }{{"train", "train"}, {"val", "valid"}, {"test", "test"}} {
		v, has := top[sp.key]
		if !has || v == "" {
			if sp.key == "test" {
				continue
			}
			return spec, fmt.Errorf("no %s: entry", sp.key)
		}
		v = unquote(v)
		lbl, err := labelsDir(v)
		if err != nil {
			return spec, fmt.Errorf("%s: %w", sp.key, err)
		}
		spec.Splits = append(spec.Splits, yoloSplit{Name: sp.key, Images: path.Clean(v), Labels: lbl, Out: sp.out})
	}
	return spec, nil
}

// labelsDir maps an image directory to its label directory the way YOLO
// does: the last "images" path element becomes "labels".
func labelsDir(img string) (string, error) {
	img = path.Clean(strings.TrimPrefix(img, "./"))
	if strings.HasPrefix(img, "[") || !filepath.IsLocal(img) || strings.Contains(img, `\`) {
		return "", fmt.Errorf("%q: want one directory relative to the dataset", img)
	}
	parts := strings.Split(img, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] == "images" {
			parts[i] = "labels"
			return strings.Join(parts, "/"), nil
		}
	}
	return "", fmt.Errorf("%q has no images/ element to find its labels by", img)
}

func parseNames(inline string, block []string) ([]string, error) {
	var names []string
	switch {
	case strings.HasPrefix(inline, "[") && strings.HasSuffix(inline, "]"):
		for _, s := range strings.Split(inline[1:len(inline)-1], ",") {
			if s = unquote(strings.TrimSpace(s)); s != "" {
				names = append(names, s)
			}
		}
	case inline != "":
		return nil, fmt.Errorf("names: %q: want a list or an indented map", inline)
	case len(block) > 0 && strings.HasPrefix(block[0], "-"):
		for _, l := range block {
			s, ok := strings.CutPrefix(l, "-")
			if !ok {
				return nil, fmt.Errorf("names: %q mixes list and map", l)
			}
			names = append(names, unquote(strings.TrimSpace(s)))
		}
	default:
		byID := map[int]string{}
		for _, l := range block {
			k, v, ok := strings.Cut(l, ":")
			id, err := strconv.Atoi(strings.TrimSpace(k))
			if !ok || err != nil || id < 0 {
				return nil, fmt.Errorf("names: %q: want N: name", l)
			}
			if _, dup := byID[id]; dup {
				return nil, fmt.Errorf("names: id %d given twice", id)
			}
			byID[id] = unquote(strings.TrimSpace(v))
		}
		for i := range len(byID) {
			n, ok := byID[i]
			if !ok {
				return nil, fmt.Errorf("names: ids must run 0..%d, %d is missing", len(byID)-1, i)
			}
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, errors.New("no names")
	}
	for _, n := range names {
		if n == "" {
			return nil, errors.New("names: empty class name")
		}
	}
	return names, nil
}

// stripComment cuts a # comment that starts a line or follows a blank, outside quotes.
func stripComment(s string) string {
	var q rune
	for i, r := range s {
		switch {
		case q != 0:
			if r == q {
				q = 0
			}
		case r == '\'' || r == '"':
			q = r
		case r == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t'):
			return s[:i]
		}
	}
	return s
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}
