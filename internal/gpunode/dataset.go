package gpunode

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// datasetLimits bound what one uploaded archive may unpack to.
type datasetLimits struct {
	MaxFiles int
	MaxBytes int64
}

// DatasetInfo is what gpunode learned from a dataset's COCO annotations.
type DatasetInfo struct {
	Images  int      `json:"images"`
	Classes []string `json:"classes"`
	Bytes   int64    `json:"bytes"`
	// partial labels (see checkPartial); both 0 for a plain COCO dataset
	NoMask        int `json:"noMaskAnnotations,omitempty"`
	NotExhaustive int `json:"notExhaustiveImages,omitempty"`
}

func (d DatasetInfo) partial() bool { return d.NoMask > 0 || d.NotExhaustive > 0 }

// extractDataset unpacks a COCO-layout zip (train/ and valid/, each with
// _annotations.coco.json; one top folder around them is allowed) into dest,
// which must not exist yet. Every write goes through an os.Root on a fresh
// temporary directory, entries that name a parent, an absolute path, a
// symlink or anything but a regular file are refused, and the file count and
// unpacked bytes are capped. On any error nothing is left at dest.
func extractDataset(zipPath, dest string, lim datasetLimits) (DatasetInfo, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return DatasetInfo{}, fmt.Errorf("not a zip archive: %w", err)
	}
	defer zr.Close()
	if len(zr.File) > lim.MaxFiles {
		return DatasetInfo{}, fmt.Errorf("archive has %d entries, limit %d", len(zr.File), lim.MaxFiles)
	}
	prefix := topFolder(zr.File)

	var rb [6]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return DatasetInfo{}, err
	}
	tmp := dest + ".tmp-" + hex.EncodeToString(rb[:])
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return DatasetInfo{}, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(tmp)
		}
	}()
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return DatasetInfo{}, err
	}
	defer root.Close()

	var total int64
	for _, f := range zr.File {
		name := strings.TrimPrefix(f.Name, prefix)
		if name == "" || strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		if strings.Contains(name, `\`) || !filepath.IsLocal(strings.TrimSuffix(name, "/")) {
			return DatasetInfo{}, fmt.Errorf("entry %q: not a plain relative path", f.Name)
		}
		mode := f.Mode()
		if mode.IsDir() {
			if err := root.MkdirAll(strings.TrimSuffix(name, "/"), 0o700); err != nil {
				return DatasetInfo{}, err
			}
			continue
		}
		if !mode.IsRegular() {
			return DatasetInfo{}, fmt.Errorf("entry %q: only regular files are allowed", f.Name)
		}
		if dir := filepath.Dir(name); dir != "." {
			if err := root.MkdirAll(dir, 0o700); err != nil {
				return DatasetInfo{}, err
			}
		}
		n, err := copyEntry(root, name, f, lim.MaxBytes-total)
		if err != nil {
			return DatasetInfo{}, err
		}
		total += n
	}

	info, err := readCOCO(root)
	if err != nil {
		return DatasetInfo{}, err
	}
	info.Bytes = total
	if err := os.Rename(tmp, dest); err != nil {
		return DatasetInfo{}, err
	}
	ok = true
	return info, nil
}

// topFolder is "x/" when every entry sits in one folder x and there is no
// train/ at the top, else "".
func topFolder(files []*zip.File) string {
	first := ""
	for _, f := range files {
		if strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		if strings.HasPrefix(f.Name, "train/") {
			return ""
		}
		top, _, found := strings.Cut(f.Name, "/")
		if !found || (first != "" && top != first) {
			return ""
		}
		first = top
	}
	if first == "" {
		return ""
	}
	return first + "/"
}

func copyEntry(root *os.Root, name string, f *zip.File, room int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	w, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, fmt.Errorf("entry %q: %w", f.Name, err)
	}
	// count what is really inflated, not what the header claims
	n, err := io.Copy(w, io.LimitReader(rc, room+1))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return n, fmt.Errorf("entry %q: %w", f.Name, err)
	}
	if n > room {
		return n, errors.New("archive unpacks to more than the size limit")
	}
	return n, nil
}

type cocoCat struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// cocoFile is what every dataset is read as. The two partial-label fields
// stay raw here so that plain datasets are not checked any harder than before.
type cocoFile struct {
	Images []struct {
		NotExhaustive json.RawMessage `json:"not_exhaustive_category_ids"`
	} `json:"images"`
	Categories  []cocoCat `json:"categories"`
	Annotations []struct {
		NoMask json.RawMessage `json:"no_mask"`
	} `json:"annotations"`
}

func (c cocoFile) usesPartial() bool {
	for _, im := range c.Images {
		if im.NotExhaustive != nil {
			return true
		}
	}
	for _, a := range c.Annotations {
		if a.NoMask != nil {
			return true
		}
	}
	return false
}

// partialFile is a file that uses the partial-label fields, read strictly.
type partialFile struct {
	Images []struct {
		ID            int     `json:"id"`
		Width         float64 `json:"width"`
		Height        float64 `json:"height"`
		NotExhaustive []int   `json:"not_exhaustive_category_ids"`
	} `json:"images"`
	Annotations []struct {
		ID           int             `json:"id"`
		BBox         []float64       `json:"bbox"`
		Segmentation json.RawMessage `json:"segmentation"`
		IsCrowd      int             `json:"iscrowd"`
		NoMask       bool            `json:"no_mask"`
	} `json:"annotations"`
}

// maxPartialCategories is what the recipe can carry per image (one bit per
// class in an int64).
const maxPartialCategories = 63

// checkPartial validates and counts the partial labels of one split:
//   - image not_exhaustive_category_ids: categories whose objects are not all
//     labelled in that image, so an unmatched prediction of them is not wrong;
//   - annotation no_mask: the box and class are known, the shape is not.
func checkPartial(f io.Reader, cats []cocoCat) (noMask, notExhaustive int, err error) {
	var p partialFile
	if err := json.NewDecoder(f).Decode(&p); err != nil {
		return 0, 0, fmt.Errorf("partial labels: %w", err)
	}
	for _, im := range p.Images {
		if len(im.NotExhaustive) == 0 {
			continue
		}
		if len(cats) > maxPartialCategories {
			return 0, 0, fmt.Errorf("not_exhaustive_category_ids: %d categories, at most %d are supported", len(cats), maxPartialCategories)
		}
		if im.Width <= 0 || im.Height <= 0 {
			return 0, 0, fmt.Errorf("image %d: not_exhaustive_category_ids needs width and height", im.ID)
		}
		for _, id := range im.NotExhaustive {
			if !slices.ContainsFunc(cats, func(c cocoCat) bool { return c.ID == id }) {
				return 0, 0, fmt.Errorf("image %d: not_exhaustive_category_ids has unknown category %d", im.ID, id)
			}
		}
		notExhaustive++
	}
	for _, a := range p.Annotations {
		if !a.NoMask {
			continue
		}
		if s := string(a.Segmentation); s != "" && s != "null" && s != "[]" {
			return 0, 0, fmt.Errorf("annotation %d: no_mask with a segmentation", a.ID)
		}
		if a.IsCrowd != 0 {
			return 0, 0, fmt.Errorf("annotation %d: no_mask on an iscrowd region", a.ID)
		}
		if len(a.BBox) != 4 || a.BBox[2] <= 0 || a.BBox[3] <= 0 {
			return 0, 0, fmt.Errorf("annotation %d: no_mask needs a bbox [x, y, w, h] with a size", a.ID)
		}
		noMask++
	}
	return noMask, notExhaustive, nil
}

func readCOCO(root *os.Root) (DatasetInfo, error) {
	var info DatasetInfo
	for _, split := range []string{"train", "valid", "test"} {
		f, err := root.Open(split + "/_annotations.coco.json")
		if errors.Is(err, os.ErrNotExist) && split == "test" {
			continue
		}
		if err != nil {
			return info, fmt.Errorf("COCO layout: need train/ and valid/ with _annotations.coco.json (%s missing)", split)
		}
		var c cocoFile
		err = json.NewDecoder(f).Decode(&c)
		if err == nil && c.usesPartial() {
			if _, err = f.Seek(0, io.SeekStart); err == nil {
				var noMask, notExhaustive int
				noMask, notExhaustive, err = checkPartial(f, c.Categories)
				info.NoMask += noMask
				info.NotExhaustive += notExhaustive
			}
		}
		f.Close()
		if err != nil {
			return info, fmt.Errorf("%s/_annotations.coco.json: %w", split, err)
		}
		info.Images += len(c.Images)
		if split == "train" {
			slices.SortFunc(c.Categories, func(a, b cocoCat) int { return a.ID - b.ID })
			for _, cat := range c.Categories {
				info.Classes = append(info.Classes, cat.Name)
			}
		}
	}
	if len(info.Classes) == 0 {
		return info, errors.New("train/_annotations.coco.json has no categories")
	}
	return info, nil
}
