package gpunode

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Server datasets: the admin registers a COCO directory that is already on
// the box (too big to upload over MCP) instead of uploading a zip. Only
// directories under a --dataset-root may be registered; the path is resolved
// through every symlink first and checked again when a job is submitted and
// when it starts. Jobs mount it read-only and nothing is copied or deleted.
// Users never see the tool or these datasets.

// resolveDir returns the absolute, symlink-free form of an existing directory
// that podman can bind-mount.
func resolveDir(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%q: give an absolute path", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%q: %w", path, err)
	}
	// podman -v splits host:container:options, so these cannot be mounted
	if strings.ContainsAny(real, ":,") || strings.ContainsFunc(real, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", fmt.Errorf("%q: a path with ':', ',' or control characters cannot be mounted", real)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", fmt.Errorf("%q: %w", path, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%q is not a directory", path)
	}
	return real, nil
}

// serverPath resolves path and checks that it lies inside an allowed root.
func (m *Manager) serverPath(path string) (string, error) {
	if len(m.roots) == 0 {
		return "", errors.New("server datasets are off: start gpunode serve with --dataset-root <dir>")
	}
	real, err := resolveDir(path)
	if err != nil {
		return "", err
	}
	for _, root := range m.roots {
		if rel, err := filepath.Rel(root, real); err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return real, nil
		}
	}
	return "", fmt.Errorf("%q (%s) is not inside a --dataset-root", path, real)
}

// checkServerDataLocked fails when a registered dataset a task uses no longer
// resolves to the same directory inside a root. Callers hold m.mu.
func (m *Manager) checkServerDataLocked(userID, name string) error {
	d := m.findDataset(userID, name)
	if d == nil || d.Path == "" {
		return nil
	}
	if real, err := m.serverPath(d.Path); err != nil || real != d.Path {
		return fmt.Errorf("server dataset %q no longer resolves to %s inside a --dataset-root; register it again", name, d.Path)
	}
	return nil
}

// RegisterDataset records a COCO directory on the box as a dataset of the
// admin's workspace. Only the admin may call it; the dataset cannot be given
// to a user.
func (m *Manager) RegisterDataset(id Identity, name, path string) (Dataset, error) {
	if id.Role != RoleAdmin {
		return Dataset{}, errors.New("only the admin may register a server dataset")
	}
	id, _ = workspace(id)
	if !nameRE.MatchString(name) {
		return Dataset{}, fmt.Errorf("dataset name %q: use 1-40 of a-z 0-9 . _ -", name)
	}
	real, err := m.serverPath(path)
	if err != nil {
		return Dataset{}, err
	}
	// read the annotations through a Root so a symlink inside cannot lead out
	root, err := os.OpenRoot(real)
	if err != nil {
		return Dataset{}, err
	}
	info, err := readCOCO(root)
	root.Close()
	if err != nil {
		return Dataset{}, fmt.Errorf("%s: %w", real, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.findDataset(id.UserID, name) != nil || m.uploading[id.UserID+"/"+name] {
		return Dataset{}, fmt.Errorf("dataset %q exists; delete it or pick a new name", name)
	}
	ds := Dataset{UserID: id.UserID, UserName: id.Name, Name: name, Path: real, DatasetInfo: info, CreatedAt: time.Now().UTC()}
	m.datasets = append(m.datasets, ds)
	if err := m.saveLocked(); err != nil {
		m.datasets = m.datasets[:len(m.datasets)-1]
		return Dataset{}, err
	}
	return ds, nil
}
