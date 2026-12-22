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
}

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

type cocoFile struct {
	Images     []struct{} `json:"images"`
	Categories []cocoCat  `json:"categories"`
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
