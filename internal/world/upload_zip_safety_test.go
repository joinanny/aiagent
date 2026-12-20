package world

import (
	"archive/zip"
	"bytes"
	"fmt"
	"hash/crc32"
	"os"
	"testing"
)

type zipEntry struct {
	name    string
	mode    os.FileMode
	method  uint16
	content []byte
}

func zipWith(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: e.method}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatalf("zip header: %v", err)
		}
		if _, err := w.Write(e.content); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// An archive is only stored, never unpacked here, but the agent will unpack
// it: one that is built to escape a folder, link out of it or blow up in size
// is refused at the door.
// zipDeclaring builds an archive whose central directory declares an
// uncompressed size the stored bytes do not have, the way a hostile archive
// can. The writer takes the sizes as given through CreateRaw.
func zipDeclaring(t *testing.T, entries ...zipDecl) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		fh := &zip.FileHeader{Name: e.name, Method: zip.Store, CompressedSize64: uint64(len(e.content)), UncompressedSize64: e.declared, CRC32: crc32.ChecksumIEEE(e.content)}
		w, err := zw.CreateRaw(fh)
		if err != nil {
			t.Fatalf("zip raw header: %v", err)
		}
		if _, err := w.Write(e.content); err != nil {
			t.Fatalf("zip raw write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

type zipDecl struct {
	name     string
	declared uint64
	content  []byte
}

// An archive is only stored, never unpacked here, but the agent will unpack
// it: one that is built to escape a folder, link out of it or blow up in size
// is refused at the door.
func TestIsZipRefusesHostileArchives(t *testing.T) {
	var many []zipEntry
	for i := 0; i < maxZipEntries+1; i++ {
		many = append(many, zipEntry{name: fmt.Sprintf("icons/%d.txt", i), method: zip.Store})
	}
	tests := []struct {
		name string
		body []byte
		want bool
	}{
		{"an icon pack", zipWith(t, zipEntry{name: "icons/a.svg", method: zip.Deflate, content: []byte("<svg/>")}, zipEntry{name: "icons/b.svg", method: zip.Store, content: []byte("<svg/>")}), true},
		{"a folder entry", zipWith(t, zipEntry{name: "icons/", method: zip.Store}, zipEntry{name: "icons/a.svg", method: zip.Store, content: []byte("x")}), true},
		{"an absolute name", zipWith(t, zipEntry{name: "/etc/passwd", method: zip.Store, content: []byte("x")}), false},
		{"a parent climb", zipWith(t, zipEntry{name: "icons/../../evil.sh", method: zip.Store, content: []byte("x")}), false},
		{"a leading parent climb", zipWith(t, zipEntry{name: "../evil.sh", method: zip.Store, content: []byte("x")}), false},
		{"a backslash climb", zipWith(t, zipEntry{name: `..\evil.sh`, method: zip.Store, content: []byte("x")}), false},
		{"a drive letter", zipWith(t, zipEntry{name: `C:/evil.sh`, method: zip.Store, content: []byte("x")}), false},
		{"a symlink", zipWith(t, zipEntry{name: "link", mode: os.ModeSymlink | 0o777, method: zip.Store, content: []byte("/etc/passwd")}), false},
		{"too many entries", zipWith(t, many...), false},
		{"a compression bomb", zipWith(t, zipEntry{name: "zeros.bin", method: zip.Deflate, content: make([]byte, 20<<20)}), false},
		{"a named pipe", zipWith(t, zipEntry{name: "pipe", mode: os.ModeNamedPipe | 0o644, method: zip.Store, content: []byte("x")}), false},
		{"a device node", zipWith(t, zipEntry{name: "dev", mode: os.ModeDevice | 0o644, method: zip.Store, content: []byte("x")}), false},
		{"a duplicate name", zipWith(t, zipEntry{name: "icons/a.svg", method: zip.Store, content: []byte("x")}, zipEntry{name: "icons/a.svg", method: zip.Store, content: []byte("y")}), false},
		{"a duplicate name after cleaning", zipWith(t, zipEntry{name: "icons/a.svg", method: zip.Store, content: []byte("x")}, zipEntry{name: "icons//a.svg", method: zip.Store, content: []byte("y")}), false},
		{"a duplicate name in another case", zipWith(t, zipEntry{name: "icons/a.svg", method: zip.Store, content: []byte("x")}, zipEntry{name: "Icons/A.svg", method: zip.Store, content: []byte("y")}), false},
		{"a git directory", zipWith(t, zipEntry{name: ".git/hooks/pre-commit", method: zip.Store, content: []byte("x")}), false},
		{"a nested git directory", zipWith(t, zipEntry{name: "app/.git/config", method: zip.Store, content: []byte("x")}), false},
		{"an upper case git directory", zipWith(t, zipEntry{name: ".GIT/config", method: zip.Store, content: []byte("x")}), false},
		{"a dot component", zipWith(t, zipEntry{name: "icons/./a.svg", method: zip.Store, content: []byte("x")}), false},
		{"a declared size that wraps uint64", zipDeclaring(t, zipDecl{name: "a.txt", declared: 100, content: make([]byte, 100)}, zipDecl{name: "b.txt", declared: ^uint64(0) - 50}), false},
		{"a large but honest archive", zipWith(t, zipEntry{name: "photo.bin", method: zip.Store, content: bytes.Repeat([]byte("ab"), 2<<20)}), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isZip(tt.body); got != tt.want {
				t.Fatalf("isZip = %v, want %v", got, tt.want)
			}
		})
	}
}
