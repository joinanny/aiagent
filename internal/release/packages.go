package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The .deb and .rpm packages a release also ships are listed in their own
// signed file, not in SHA256SUMS: an aiagent installed before packages existed
// refuses any SHA256SUMS line that is not a tar.gz (ParseSums), and would stop
// updating itself. Neither self-update nor Verify reads this file or uses a
// package; `aiagent verify-release` checks it for a person who downloaded one.
const (
	PackageSumsFile = "SHA256SUMS.packages"
	PackageSigFile  = "SHA256SUMS.packages.sig"
)

var packageRE = regexp.MustCompile(`^aiagent_([0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6})_linux_(amd64|arm64)\.(deb|rpm)$`)

// ParsePackageSums reads SHA256SUMS.packages: one "<sha256>  <package>" per
// line, only package names a release ships, each once, all of one version.
func ParsePackageSums(sums []byte) (map[string]string, error) {
	out := map[string]string{}
	ver := ""
	for _, line := range strings.Split(strings.TrimRight(string(sums), "\n"), "\n") {
		hash, name, ok := strings.Cut(line, "  ")
		m := packageRE.FindStringSubmatch(name)
		if !ok || !hashRE.MatchString(hash) || m == nil {
			return nil, fmt.Errorf("%s: unexpected line %q", PackageSumsFile, truncate(line, 120))
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("%s lists %s twice", PackageSumsFile, name)
		}
		if ver != "" && m[1] != ver {
			return nil, fmt.Errorf("%s mixes versions", PackageSumsFile)
		}
		ver = m[1]
		out[name] = hash
	}
	return out, nil
}

// VerifyPackages checks the package list in dir, when there is one: its
// signature, then every listed package that is in dir against its hash. A
// package file in dir that the list does not name is refused. It returns the
// names it checked; no list at all returns none and no error.
func VerifyPackages(dir string, pub ed25519.PublicKey) ([]string, error) {
	if _, err := os.Stat(filepath.Join(dir, PackageSumsFile)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	sums, err := readCapped(filepath.Join(dir, PackageSumsFile), MaxSums)
	if err != nil {
		return nil, err
	}
	sig, err := readCapped(filepath.Join(dir, PackageSigFile), MaxSig)
	if err != nil {
		return nil, err
	}
	if err := VerifySignature(sums, sig, pub); err != nil {
		return nil, fmt.Errorf("%s: %w", PackageSumsFile, err)
	}
	listed, err := ParsePackageSums(sums)
	if err != nil {
		return nil, err
	}
	present, err := filepath.Glob(filepath.Join(dir, "aiagent_*"))
	if err != nil {
		return nil, err
	}
	var checked []string
	for _, p := range present {
		name := filepath.Base(p)
		if !packageRE.MatchString(name) {
			continue
		}
		want, ok := listed[name]
		if !ok {
			return nil, fmt.Errorf("%s is not listed in %s", name, PackageSumsFile)
		}
		got, err := fileSum(p)
		if err != nil {
			return nil, err
		}
		if got != want {
			return nil, fmt.Errorf("%s: sha256 does not match %s", name, PackageSumsFile)
		}
		checked = append(checked, name)
	}
	sort.Strings(checked)
	return checked, nil
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
