package gpunode

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const cocoJSON = `{"images":[{"id":1,"file_name":"a.jpg"},{"id":2,"file_name":"b.jpg"}],
"categories":[{"id":1,"name":"smoke"},{"id":0,"name":"flare_stack"}],"annotations":[]}`

type zentry struct {
	name, body string
	mode       os.FileMode
}

func writeZip(t *testing.T, entries []zentry) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(e.body))
	}
	zw.Close()
	p := filepath.Join(t.TempDir(), "up.zip")
	os.WriteFile(p, buf.Bytes(), 0o600)
	return p
}

func goodCOCO() []zentry {
	return []zentry{
		{name: "train/_annotations.coco.json", body: cocoJSON},
		{name: "train/a.jpg", body: "x"}, {name: "train/b.jpg", body: "y"},
		{name: "valid/_annotations.coco.json", body: cocoJSON},
		{name: "valid/a.jpg", body: "x"},
	}
}

var testLimits = datasetLimits{MaxFiles: 100, MaxBytes: 1 << 20}

func TestExtractDatasetReadsCOCOLayout(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "ds")
	info, err := extractDataset(writeZip(t, goodCOCO()), dest, testLimits)
	if err != nil {
		t.Fatal(err)
	}
	if info.Images != 4 || !reflect.DeepEqual(info.Classes, []string{"flare_stack", "smoke"}) {
		t.Fatalf("info %+v", info)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "train", "b.jpg")); string(b) != "y" {
		t.Fatalf("train/b.jpg = %q", b)
	}
}

func TestExtractDatasetAcceptsOneTopFolder(t *testing.T) {
	var es []zentry
	for _, e := range goodCOCO() {
		e.name = "mydata/" + e.name
		es = append(es, e)
	}
	dest := filepath.Join(t.TempDir(), "ds")
	if _, err := extractDataset(writeZip(t, es), dest, testLimits); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "train", "_annotations.coco.json")); err != nil {
		t.Fatal(err)
	}
}

func TestExtractDatasetRejectsUnsafeOrBadArchives(t *testing.T) {
	cases := map[string][]zentry{
		"parent dir":    append(goodCOCO(), zentry{name: "../evil.txt", body: "x"}),
		"nested parent": append(goodCOCO(), zentry{name: "train/../../evil.txt", body: "x"}),
		"absolute":      append(goodCOCO(), zentry{name: "/tmp/evil.txt", body: "x"}),
		"backslash":     append(goodCOCO(), zentry{name: `..\evil.txt`, body: "x"}),
		"symlink":       append(goodCOCO(), zentry{name: "train/link", body: "/etc/passwd", mode: os.ModeSymlink | 0o777}),
		"no valid":      goodCOCO()[:3],
		"bad json":      {{name: "train/_annotations.coco.json", body: "{"}, {name: "valid/_annotations.coco.json", body: cocoJSON}},
		"too big":       append(goodCOCO(), zentry{name: "train/big.jpg", body: strings.Repeat("z", 2<<20)}),
	}
	for name, es := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dest := filepath.Join(root, "ds")
			if _, err := extractDataset(writeZip(t, es), dest, testLimits); err == nil {
				t.Fatal("accepted")
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Errorf("dest left behind: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "evil.txt")); err == nil {
				t.Error("wrote outside dest")
			}
		})
	}
	many := goodCOCO()
	for i := range 120 {
		many = append(many, zentry{name: "train/f" + string(rune('a'+i%26)) + strings.Repeat("x", i) + ".jpg", body: "x"})
	}
	if _, err := extractDataset(writeZip(t, many), filepath.Join(t.TempDir(), "ds"), testLimits); err == nil {
		t.Error("too many files accepted")
	}
}

// cocoWith is a dataset whose train annotations are body and whose valid ones are plain.
func cocoWith(body string) []zentry {
	return []zentry{
		{name: "train/_annotations.coco.json", body: body},
		{name: "valid/_annotations.coco.json", body: cocoJSON},
	}
}

const partialCats = `"categories":[{"id":0,"name":"flame"},{"id":4,"name":"flare_stack"}]`

func TestExtractDatasetCountsPartialLabels(t *testing.T) {
	body := `{"images":[{"id":1,"file_name":"a.jpg","width":8,"height":6,"not_exhaustive_category_ids":[4]},
{"id":2,"file_name":"b.jpg","width":8,"height":6,"not_exhaustive_category_ids":[]},{"id":3,"file_name":"c.jpg"}],` + partialCats + `,
"annotations":[{"id":0,"image_id":1,"category_id":0,"bbox":[1,1,2,2],"segmentation":[],"no_mask":true},
{"id":1,"image_id":2,"category_id":0,"bbox":[1,1,2,2],"segmentation":[[1,1,3,1,3,3]],"no_mask":false}]}`
	info, err := extractDataset(writeZip(t, cocoWith(body)), filepath.Join(t.TempDir(), "ds"), testLimits)
	if err != nil {
		t.Fatal(err)
	}
	if info.NoMask != 1 || info.NotExhaustive != 1 {
		t.Fatalf("no-mask annotations %d, not-exhaustive images %d, want 1 and 1", info.NoMask, info.NotExhaustive)
	}
}

func TestExtractDatasetRefusesBadPartialLabels(t *testing.T) {
	img := func(fields string) string {
		return `{"images":[{"id":1,"file_name":"a.jpg",` + fields + `}],` + partialCats + `,"annotations":[]}`
	}
	ann := func(fields string) string {
		return `{"images":[{"id":1,"file_name":"a.jpg"}],` + partialCats + `,"annotations":[{"id":0,"image_id":1,"category_id":0,` + fields + `}]}`
	}
	many := make([]string, 64)
	for i := range many {
		many[i] = fmt.Sprintf(`{"id":%d,"name":"c%d"}`, i, i)
	}
	for name, body := range map[string]string{
		"not a list":            img(`"width":8,"height":6,"not_exhaustive_category_ids":4`),
		"names, not ids":        img(`"width":8,"height":6,"not_exhaustive_category_ids":["flare_stack"]`),
		"unknown category":      img(`"width":8,"height":6,"not_exhaustive_category_ids":[2]`),
		"no image size":         img(`"not_exhaustive_category_ids":[4]`),
		"no_mask not a boolean": ann(`"bbox":[1,1,2,2],"no_mask":1`),
		"no_mask with a shape":  ann(`"bbox":[1,1,2,2],"segmentation":[[1,1,3,1,3,3]],"no_mask":true`),
		"no_mask without a box": ann(`"no_mask":true`),
		"no_mask, empty box":    ann(`"bbox":[1,1,0,2],"no_mask":true`),
		"no_mask on a crowd":    ann(`"bbox":[1,1,2,2],"iscrowd":1,"no_mask":true`),
		"too many categories": `{"images":[{"id":1,"width":8,"height":6,"not_exhaustive_category_ids":[4]}],"categories":[` +
			strings.Join(many, ",") + `],"annotations":[]}`,
	} {
		dest := filepath.Join(t.TempDir(), "ds")
		if _, err := extractDataset(writeZip(t, cocoWith(body)), dest, testLimits); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Fields gpunode does not read must not start to fail plain datasets.
func TestExtractDatasetLeavesPlainAnnotationsAlone(t *testing.T) {
	body := `{"images":[{"id":"x1","width":"8"}],"categories":[{"id":0,"name":"flame"}],
"annotations":[{"id":0,"image_id":"x1","bbox":["1",1,2],"segmentation":{"counts":"04","size":[4,4]},"iscrowd":true}]}`
	info, err := extractDataset(writeZip(t, cocoWith(body)), filepath.Join(t.TempDir(), "ds"), testLimits)
	if err != nil {
		t.Fatal(err)
	}
	if info.NoMask != 0 || info.NotExhaustive != 0 {
		t.Errorf("info %+v", info)
	}
}
